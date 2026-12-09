package agent

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// TeamCoordinator 实现同会话树多 Agent 共享的进程内协作总线：
//  1. 共享任务板（DAG + 原子认领锁 + 完成自动解锁下游）；
//  2. 进程内点对点/广播邮箱（活跃子 Agent 经 QueueNoticePassive 即时投递，零磁盘轮询）。
type TeamCoordinator struct {
	mu       sync.Mutex
	nextTask int
	nextMsg  int
	tasks    []*sessiondata.TeamTask
	byID     map[string]*sessiondata.TeamTask
	messages []sessiondata.PeerMessage
	readPos  map[string]int
	live     map[string]func(string) // 活跃成员 id / agentID → 被动通告投递口
}

// NewTeamCoordinator 创建会话树级协作总线。
func NewTeamCoordinator() *TeamCoordinator {
	return &TeamCoordinator{
		byID:    make(map[string]*sessiondata.TeamTask),
		readPos: make(map[string]int),
		live:    make(map[string]func(string)),
	}
}

// RegisterMember 注册运行中成员的被动通告入口，返回注销函数。
func (c *TeamCoordinator) RegisterMember(keys []string, notify func(string)) func() {
	if c == nil || notify == nil {
		return func() {}
	}
	c.mu.Lock()
	var added []string
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k != "" {
			c.live[k] = notify
			added = append(added, k)
		}
	}
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		for _, k := range added {
			delete(c.live, k)
		}
		c.mu.Unlock()
	}
}

func (c *TeamCoordinator) CreateTask(title, desc string, blockedBy []string) (sessiondata.TeamTask, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return sessiondata.TeamTask{}, fmt.Errorf("任务标题不能为空")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextTask++
	id := fmt.Sprintf("T%d", c.nextTask)
	var cleanDeps []string
	hasOpenDep := false
	for _, dep := range blockedBy {
		dep = strings.TrimSpace(dep)
		if dep == "" {
			continue
		}
		cleanDeps = append(cleanDeps, dep)
		if dt, ok := c.byID[dep]; !ok || dt.Status != "done" {
			hasOpenDep = true
		}
	}
	status := "pending"
	if hasOpenDep {
		status = "blocked"
	}
	t := &sessiondata.TeamTask{
		ID:          id,
		Title:       title,
		Description: strings.TrimSpace(desc),
		Status:      status,
		BlockedBy:   cleanDeps,
		UpdatedAt:   time.Now(),
	}
	c.tasks = append(c.tasks, t)
	c.byID[id] = t
	return *t, nil
}

func (c *TeamCoordinator) ListTasks() []sessiondata.TeamTask {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]sessiondata.TeamTask, 0, len(c.tasks))
	for _, t := range c.tasks {
		cp := *t
		cp.BlockedBy = append([]string(nil), t.BlockedBy...)
		out = append(out, cp)
	}
	return out
}

func (c *TeamCoordinator) ClaimTask(id, assignee string) (sessiondata.TeamTask, error) {
	id = strings.TrimSpace(id)
	assignee = strings.TrimSpace(assignee)
	if id == "" {
		return sessiondata.TeamTask{}, fmt.Errorf("claim 需要任务 id")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.byID[id]
	if !ok {
		return sessiondata.TeamTask{}, fmt.Errorf("任务 %q 不存在", id)
	}
	if t.Status == "done" {
		return sessiondata.TeamTask{}, fmt.Errorf("任务 %s 已完成", id)
	}
	if t.Status == "blocked" {
		return sessiondata.TeamTask{}, fmt.Errorf("任务 %s 仍被前置任务阻塞（blocked_by: %s）", id, strings.Join(t.BlockedBy, ", "))
	}
	if t.Status == "in_progress" && t.Assignee != "" && t.Assignee != assignee {
		return sessiondata.TeamTask{}, fmt.Errorf("任务 %s 已被 %s 认领，避免重复执行", id, t.Assignee)
	}
	t.Status = "in_progress"
	t.Assignee = assignee
	t.UpdatedAt = time.Now()
	return *t, nil
}

func (c *TeamCoordinator) CompleteTask(id, assignee, note string) (sessiondata.TeamTask, []string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return sessiondata.TeamTask{}, nil, fmt.Errorf("complete 需要任务 id")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.byID[id]
	if !ok {
		return sessiondata.TeamTask{}, nil, fmt.Errorf("任务 %q 不存在", id)
	}
	t.Status = "done"
	if t.Assignee == "" && assignee != "" {
		t.Assignee = assignee
	}
	t.ResultNote = strings.TrimSpace(note)
	t.UpdatedAt = time.Now()

	// 自动解锁所有依赖已全部完成的下游任务
	var unblocked []string
	for _, other := range c.tasks {
		if other.Status != "blocked" {
			continue
		}
		ready := true
		for _, dep := range other.BlockedBy {
			if dt, ok := c.byID[dep]; !ok || dt.Status != "done" {
				ready = false
				break
			}
		}
		if ready {
			other.Status = "pending"
			other.UpdatedAt = time.Now()
			unblocked = append(unblocked, other.ID)
		}
	}
	return *t, unblocked, nil
}

func (c *TeamCoordinator) SendPeerMessage(from, to, body string) (sessiondata.PeerMessage, error) {
	to = strings.TrimSpace(to)
	body = strings.TrimSpace(body)
	if to == "" || body == "" {
		return sessiondata.PeerMessage{}, fmt.Errorf("send 需要填写 to 与 body")
	}
	c.mu.Lock()
	c.nextMsg++
	msg := sessiondata.PeerMessage{
		ID:        fmt.Sprintf("M%d", c.nextMsg),
		From:      strings.TrimSpace(from),
		To:        to,
		Body:      body,
		CreatedAt: time.Now(),
	}
	c.messages = append(c.messages, msg)

	// 收集需要即时推送的活跃成员回调（锁外调用避免重入死锁）
	var targets []func(string)
	seenFn := map[string]bool{}
	if strings.EqualFold(to, "all") {
		for k, fn := range c.live {
			if k == from || seenFn[k] {
				continue
			}
			seenFn[k] = true
			targets = append(targets, fn)
		}
	} else if fn, ok := c.live[to]; ok {
		targets = append(targets, fn)
	}
	c.mu.Unlock()

	notice := fmt.Sprintf("%s[协作消息 %s 来自 %s → %s] %s", SystemNoticePrefix, msg.ID, msg.From, msg.To, msg.Body)
	for _, fn := range targets {
		fn(notice)
	}
	return msg, nil
}

func (c *TeamCoordinator) ReadInbox(recipient string) []sessiondata.PeerMessage {
	recipient = strings.TrimSpace(recipient)
	c.mu.Lock()
	defer c.mu.Unlock()
	pos := c.readPos[recipient]
	var out []sessiondata.PeerMessage
	for i := pos; i < len(c.messages); i++ {
		m := c.messages[i]
		if m.From == recipient {
			continue
		}
		if strings.EqualFold(m.To, "all") || m.To == recipient {
			out = append(out, m)
		}
	}
	c.readPos[recipient] = len(c.messages)
	return out
}
