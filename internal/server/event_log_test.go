package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/moyunteng/lxcode/internal/protocol"
)

func TestSessionEventLogReplayAndGapDetection(t *testing.T) {
	log := newSessionEventLog()
	s1, raw1 := log.record("sess-1", protocol.EventDelta, protocol.DeltaParams{SessionID: "sess-1", Kind: "text", Text: "a"})
	s2, raw2 := log.record("sess-1", protocol.EventDelta, protocol.DeltaParams{SessionID: "sess-1", Kind: "text", Text: "b"})
	s3, _ := log.record("sess-1", protocol.EventBusy, protocol.BusyParams{SessionID: "sess-1", Busy: false})

	if s1 != 1 || s2 != 2 || s3 != 3 {
		t.Fatalf("event_seq 应单调递增: got %d,%d,%d", s1, s2, s3)
	}
	if !strings.Contains(string(raw1), `"event_seq":1`) || !strings.Contains(string(raw2), `"event_seq":2`) {
		t.Fatalf("事件 JSON 应带 event_seq: %s / %s", string(raw1), string(raw2))
	}
	var chk map[string]any
	if err := json.Unmarshal(raw1, &chk); err != nil {
		t.Fatalf("注入 event_seq 后必须是合法 JSON: %v", err)
	}

	// 正常增量补发 after_seq=1 → 返回 seq 2, 3
	rep := log.replay("sess-1", 1)
	if rep.Gap || rep.LatestSeq != 3 || len(rep.Events) != 2 || rep.Events[0].Seq != 2 || rep.Events[1].Seq != 3 {
		t.Fatalf("增量补发异常: %+v", rep)
	}

	// 已经最新 after_seq=3 → 空列表且 gap=false
	up := log.replay("sess-1", 3)
	if up.Gap || len(up.Events) != 0 || up.LatestSeq != 3 {
		t.Fatalf("已追平时应返回空且 gap=false: %+v", up)
	}

	// 超出环缓冲容量 → gap=true
	for i := 0; i < sessionEventRingCap+20; i++ {
		log.record("sess-1", protocol.EventDelta, protocol.DeltaParams{SessionID: "sess-1", Kind: "text", Text: "x"})
	}
	gapped := log.replay("sess-1", 2)
	if !gapped.Gap {
		t.Fatalf("环缓冲溢出后旧游标应返回 gap=true: %+v", gapped)
	}
}
