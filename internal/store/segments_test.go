package store

import (
	"testing"

	"github.com/moyunteng/lxcode/internal/llm"
)

func TestSegmentsLifecycleAndIsolation(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	id, err := st.Create()
	if err != nil {
		t.Fatal(err)
	}
	// Segment 1
	s1u, err := st.AppendMsg(id, llm.Message{Role: "user", Content: "第一段的问题"})
	if err != nil {
		t.Fatal(err)
	}
	s1a, err := st.AppendMsg(id, llm.Message{Role: "assistant", Content: "第一段的回答"})
	if err != nil {
		t.Fatal(err)
	}
	// /clear with handoff
	brk, err := st.AppendMsg(id, llm.Message{Role: "user", Content: "接手排查登录问题", Notice: true, SegmentBreak: true})
	if err != nil {
		t.Fatal(err)
	}
	handoffNote, err := st.AppendMsg(id, llm.Message{Role: "user", Content: "[上一段交接] 接手排查登录问题", Notice: true})
	if err != nil {
		t.Fatal(err)
	}
	// Segment 2
	s2u, err := st.AppendMsg(id, llm.Message{Role: "user", Content: "第二段的新任务"})
	if err != nil {
		t.Fatal(err)
	}
	s2a, err := st.AppendMsg(id, llm.Message{Role: "assistant", Content: "第二段的结论"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Load must ONLY return active segment messages (after segment_break)
	active, err := st.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 3 || active[0].Seq != handoffNote || active[1].Seq != s2u || active[2].Seq != s2a {
		t.Fatalf("Load 应只返回当前活跃段消息: %+v", active)
	}

	// 2. LoadTail must also stop at segment_break with atRoot=true
	tail, atRoot, err := st.LoadTail(id, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if !atRoot || len(tail) != 3 {
		t.Fatalf("LoadTail 应在分界线处停止且 atRoot=true: atRoot=%v len=%d", atRoot, len(tail))
	}

	// 3. ListSegments returns both segments with segment 2 active
	segs, err := st.ListSegments(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 2 {
		t.Fatalf("期望 2 个对话段，实际 %+v", segs)
	}
	if segs[0].StartSeq != s1u || segs[0].EndSeq != s1a || segs[0].Turns != 1 || segs[0].Active {
		t.Fatalf("第 1 段元信息不符: %+v", segs[0])
	}
	if segs[1].BreakSeq != brk || segs[1].StartSeq != handoffNote || segs[1].EndSeq != s2a || segs[1].Turns != 1 || !segs[1].Active || segs[1].Handoff != "接手排查登录问题" {
		t.Fatalf("第 2 段元信息不符: %+v", segs[1])
	}

	// 4. LoadSegment lazy-loads segment 1
	seg1Msgs, err := st.LoadSegment(id, segs[0].StartSeq, segs[0].EndSeq)
	if err != nil {
		t.Fatal(err)
	}
	if len(seg1Msgs) != 2 || seg1Msgs[0].Content != "第一段的问题" {
		t.Fatalf("LoadSegment(段1) 结果不符: %+v", seg1Msgs)
	}

	// 5. AppendCheckpoint inside segment 2 must preserve chain back to segment 1
	cpSeq, err := st.AppendCheckpoint(id, llm.Message{Role: "user", Content: "## 摘要"}, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if cpSeq <= 0 {
		t.Fatal("检查点 seq 应为正")
	}
	segsAfterCP, err := st.ListSegments(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(segsAfterCP) != 2 {
		t.Fatalf("压缩第 2 段后跨段父链应保持完整，期望 2 段，实际 %+v", segsAfterCP)
	}

	// 6. SessionStatsOf counts only real user turns across all segments (excludes break & notice)
	stats, err := st.SessionStatsOf(id)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Turns != 2 {
		t.Fatalf("期望统计 2 轮真实用户消息，实际 %d", stats.Turns)
	}
}
