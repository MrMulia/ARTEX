package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	actool "github.com/Autumn-27/norma/tool"
)

const (
	externalDriverOwner     = "external"
	driverEventQueueMax     = 64
	driverWritebackPreview  = 400
	driverAutoCheckpointMax = 5
)

var externalDriverToolSeq atomic.Uint64

func nextExternalDriverToolUseID() string {
	return fmt.Sprintf("ext-%d-%d", time.Now().UnixNano(), externalDriverToolSeq.Add(1))
}

func (s *Server) emitExternalDriverTool(t *Task, nodeID *int64, worker, toolName string, input []byte, output string, isError bool) {
	id := nextExternalDriverToolUseID()
	in := string(input)
	s.engine.emitActivity(t, db.Activity{
		NodeID: nodeID, Worker: worker, Kind: "tool_use", Tool: toolName, ToolUseID: id,
		Summary: toolName + " " + preview(in, 200), Detail: in,
	})
	s.engine.emitActivity(t, db.Activity{
		NodeID: nodeID, Worker: worker, Kind: "tool_result", Tool: toolName, ToolUseID: id,
		IsError: isError, Summary: preview(output, 200), Detail: output,
	})
}

// externalDriverSession is one claimed intent on one worker lane.
type externalDriverSession struct {
	mu                sync.Mutex
	worker            string
	intent            *db.Node
	token             string
	claimedAt         time.Time
	stopHB            func()
	cancel            context.CancelCauseFunc
	ctx               context.Context
	wroteBack         bool
	writebackNotified bool
	promptSent        bool
	execCalls         int
	previews          []string
}

// externalDriverPool holds the worker lanes for one external-driver task.
type externalDriverPool struct {
	mu    sync.Mutex
	lanes map[string]*externalDriverSession
}

type driverEvent struct {
	Kind     string `json:"kind"`
	TaskID   string `json:"task_id"`
	Worker   string `json:"worker,omitempty"`
	IntentID int64  `json:"intent_id,omitempty"`
	Summary  string `json:"summary"`
	At       string `json:"at"`
}

type driverEventQueue struct {
	mu     sync.Mutex
	events []driverEvent
}

func (s *Server) driverPool(taskID string) *externalDriverPool {
	if v, ok := s.driverSessions.Load(taskID); ok {
		return v.(*externalDriverPool)
	}
	pool := &externalDriverPool{lanes: map[string]*externalDriverSession{}}
	actual, _ := s.driverSessions.LoadOrStore(taskID, pool)
	return actual.(*externalDriverPool)
}

func (s *Server) driverLaneCount() int {
	if s != nil && s.m != nil {
		if n := s.m.Workers(); n > 0 {
			return n
		}
	}
	return 3
}

func driverLaneName(i int) string {
	return fmt.Sprintf("work#%d", i)
}

func (s *Server) driverSession(taskID string) *externalDriverSession {
	pool := s.driverPool(taskID)
	pool.mu.Lock()
	defer pool.mu.Unlock()
	for i := 1; i <= s.driverLaneCount(); i++ {
		if sess := pool.lanes[driverLaneName(i)]; sess != nil {
			return sess
		}
	}
	return nil
}

func (s *Server) dropDriverSession(taskID string) {
	s.releaseExternalDriver(taskID)
}

func (sess *externalDriverSession) release() {
	if sess == nil {
		return
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.stopHB != nil {
		sess.stopHB()
		sess.stopHB = nil
	}
	if sess.cancel != nil {
		sess.cancel(nil)
		sess.cancel = nil
	}
}

func (s *Server) requireExternalTask(w http.ResponseWriter, r *http.Request) (*Task, bool) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return nil, false
	}
	if !t.UsesDriverAPI() {
		writeErr(w, 400, "task driver does not expose the outside-driver API")
		return nil, false
	}
	return t, true
}

func (s *Server) requireExternalWorkers(w http.ResponseWriter, r *http.Request) (*Task, bool) {
	t, ok := s.requireExternalTask(w, r)
	if !ok {
		return nil, false
	}
	if !t.ExternalWorkers() {
		writeErr(w, 400, "this task uses inner LLM workers; claim lanes through the engine")
		return nil, false
	}
	return t, true
}

func (s *Server) requireExternalPlanner(w http.ResponseWriter, r *http.Request) (*Task, bool) {
	t, ok := s.requireExternalTask(w, r)
	if !ok {
		return nil, false
	}
	if !t.ExternalPlanner() {
		writeErr(w, 400, "this task uses the inner LLM planner")
		return nil, false
	}
	return t, true
}

func (s *Server) driverReady(t *Task) error {
	lifecycle := t.lifecycleSnapshot()
	if isTerminalStatus(lifecycle.Status) {
		return fmt.Errorf("task is %s", lifecycle.Status)
	}
	if lifecycle.Paused || s.engine.IsPaused(t.ID) {
		return fmt.Errorf("task is paused")
	}
	if lifecycle.Queued {
		return fmt.Errorf("task is queued")
	}
	if !s.engine.Started(t.ID) {
		return fmt.Errorf("task engine is not running")
	}
	return nil
}

func (s *Server) driverClaimedID(taskID string) bool {
	return len(s.driverClaimedLanes(taskID)) > 0
}

func (s *Server) driverClaimed(taskID string) (int64, bool) {
	lanes := s.driverClaimedLanes(taskID)
	if len(lanes) == 0 {
		return 0, false
	}
	id, _ := lanes[0]["intent_id"].(int64)
	return id, id > 0
}

func (s *Server) driverClaimedLanes(taskID string) []map[string]any {
	pool := s.driverPool(taskID)
	pool.mu.Lock()
	defer pool.mu.Unlock()
	out := make([]map[string]any, 0, len(pool.lanes))
	for i := 1; i <= s.driverLaneCount(); i++ {
		name := driverLaneName(i)
		sess := pool.lanes[name]
		if sess == nil {
			continue
		}
		sess.mu.Lock()
		if sess.intent != nil {
			item := map[string]any{
				"worker":    name,
				"intent_id": sess.intent.ID,
				"intent":    sess.intent,
			}
			if !sess.wroteBack && sess.execCalls > 0 {
				item["writeback_required"] = true
			}
			out = append(out, item)
		}
		sess.mu.Unlock()
	}
	return out
}

func (s *Server) resolveDriverLane(taskID, worker string, intentID int64) (*externalDriverSession, error) {
	pool := s.driverPool(taskID)
	pool.mu.Lock()
	defer pool.mu.Unlock()
	worker = strings.TrimSpace(worker)
	if worker != "" {
		sess := pool.lanes[worker]
		if sess == nil {
			return nil, fmt.Errorf("worker %s has no claimed intent", worker)
		}
		return sess, nil
	}
	if intentID > 0 {
		for _, sess := range pool.lanes {
			if sess == nil {
				continue
			}
			sess.mu.Lock()
			held := sess.intent
			sess.mu.Unlock()
			if held != nil && held.ID == intentID {
				return sess, nil
			}
		}
		return nil, fmt.Errorf("intent #%d is not claimed", intentID)
	}
	var found *externalDriverSession
	n := 0
	for i := 1; i <= s.driverLaneCount(); i++ {
		if sess := pool.lanes[driverLaneName(i)]; sess != nil {
			found = sess
			n++
		}
	}
	if n == 0 {
		return nil, nil
	}
	if n > 1 {
		return nil, fmt.Errorf("multiple worker lanes are claimed; pass worker")
	}
	return found, nil
}

func (s *Server) allocDriverLane(taskID, want string) (string, error) {
	pool := s.driverPool(taskID)
	pool.mu.Lock()
	defer pool.mu.Unlock()
	want = strings.TrimSpace(want)
	if want != "" {
		ok := false
		for i := 1; i <= s.driverLaneCount(); i++ {
			if driverLaneName(i) == want {
				ok = true
				break
			}
		}
		if !ok {
			return "", fmt.Errorf("unknown worker %s", want)
		}
		if pool.lanes[want] != nil {
			return "", fmt.Errorf("worker %s already holds a claimed intent", want)
		}
		return want, nil
	}
	for i := 1; i <= s.driverLaneCount(); i++ {
		name := driverLaneName(i)
		if pool.lanes[name] == nil {
			return name, nil
		}
	}
	return "", fmt.Errorf("all %d worker lanes are claimed", s.driverLaneCount())
}

func (s *Server) putDriverLane(taskID, worker string, sess *externalDriverSession) {
	pool := s.driverPool(taskID)
	pool.mu.Lock()
	pool.lanes[worker] = sess
	pool.mu.Unlock()
}

func (s *Server) takeDriverLane(taskID, worker string) *externalDriverSession {
	pool := s.driverPool(taskID)
	pool.mu.Lock()
	defer pool.mu.Unlock()
	sess := pool.lanes[worker]
	delete(pool.lanes, worker)
	return sess
}

func (s *Server) driverOverview(w http.ResponseWriter, r *http.Request) {
	tasks := make([]map[string]any, 0)
	if s.m != nil {
		for _, t := range s.m.List() {
			if t == nil || !t.UsesDriverAPI() {
				continue
			}
			item := map[string]any{
				"id":          t.ID,
				"name":        t.Name,
				"description": t.Description,
				"goal":        t.Goal,
				"status":      s.resolvedTaskStatus(t),
				"started":     s.engine != nil && s.engine.Started(t.ID),
				"paused":      s.engine != nil && s.engine.IsPaused(t.ID),
				"frontier":    0,
				"workers":     s.driverLaneCount(),
				"driver":      t.Driver,
			}
			if t.Store != nil {
				if frontier, err := t.Store.ReadyFrontier(50); err == nil {
					item["frontier"] = len(frontier)
				}
			}
			if intentID, ok := s.driverClaimed(t.ID); ok {
				item["claimed_intent_id"] = intentID
			}
			if lanes := s.driverClaimedLanes(t.ID); len(lanes) > 0 {
				item["claimed_lanes"] = lanes
			}
			tasks = append(tasks, item)
		}
	}
	writeJSON(w, 200, map[string]any{"tasks": tasks})
}

func (s *Server) driverStatus(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalTask(w, r)
	if !ok {
		return
	}
	frontier, err := t.Store.ReadyFrontier(50)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	lanes := s.driverClaimedLanes(t.ID)
	out := map[string]any{
		"task_id":       t.ID,
		"driver":        t.Driver,
		"status":        s.resolvedTaskStatus(t),
		"started":       s.engine.Started(t.ID),
		"frontier":      frontier,
		"workers":       s.driverLaneCount(),
		"claimed_lanes": lanes,
		"events":        s.peekDriverEvents(t.ID),
	}
	if sess := s.driverSession(t.ID); sess != nil {
		sess.mu.Lock()
		if sess.intent != nil {
			out["claimed"] = sess.intent
			out["claimed_worker"] = sess.worker
		}
		sess.mu.Unlock()
	}
	s.attachPlannerPoll(t, out)
	if pending := s.pendingDriverProposals(t.ID); len(pending) > 0 {
		out["proposals"] = pending
	}
	writeJSON(w, 200, out)
}

func (s *Server) driverTools(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalTask(w, r)
	if !ok {
		return
	}
	rt, err := s.assembleDriverTools(r.Context(), t, nil, externalDriverOwner)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	names := make([]map[string]any, 0, len(rt.Tools))
	for _, tool := range rt.Tools {
		names = append(names, map[string]any{
			"name":         tool.Name(),
			"description":  tool.Description(),
			"input_schema": tool.InputSchema(),
			"read_only":    agent.ExternalDriverUnclaimed(tool.Name()) || tool.IsReadOnly(nil),
		})
	}
	writeJSON(w, 200, map[string]any{"tools": names})
}

func (s *Server) driverCatalog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"tools": agent.ExternalDriverCatalog()})
}

func (s *Server) driverClaim(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalWorkers(w, r)
	if !ok {
		return
	}
	if err := s.driverReady(t); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	var req struct {
		IntentID int64  `json:"intent_id"`
		Worker   string `json:"worker"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, 400, "bad json: "+err.Error())
			return
		}
	}
	lane, err := s.allocDriverLane(t.ID, req.Worker)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	var intent *db.Node
	var token string
	claimedAt := time.Now()
	if req.IntentID > 0 {
		node, err := t.Store.GetNode(req.IntentID)
		if err != nil || node == nil || node.Kind != "intent" {
			writeErr(w, 404, "intent not found")
			return
		}
		tok, err := t.Store.ClaimIntentToken(node.ID, lane)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if tok == "" {
			writeErr(w, 409, "intent is not claimable")
			return
		}
		intent, token = node, tok
	} else {
		intent, token, claimedAt = s.engine.claimNext(t, lane)
		if intent == nil {
			writeErr(w, 409, "no claimable intent")
			return
		}
	}
	ectx := s.engine.execContextFor(s.ctx, t.ID)
	if ectx.Err() != nil {
		_ = t.Store.SettleIntentClaim(intent.ID, token, "open")
		writeErr(w, 409, "task is not running")
		return
	}
	workCtx, cancel := context.WithCancelCause(ectx)
	stopHB := startClaimHeartbeat(t.Store, db.IntentClaimHeartbeatInterval, lane, intent.ID, token, claimedAt, cancel)
	sess := &externalDriverSession{
		worker: lane, intent: intent, token: token, claimedAt: claimedAt,
		stopHB: stopHB, cancel: cancel, ctx: workCtx, promptSent: true,
	}
	s.putDriverLane(t.ID, lane, sess)
	go func() {
		<-workCtx.Done()
		s.releaseDriverLaneIf(t.ID, lane, sess)
	}()
	s.engine.emitActivity(t, db.Activity{
		NodeID: &intent.ID, Worker: "planner", Kind: "text",
		Summary: fmt.Sprintf("Dispatched intent #%d to %s.", intent.ID, lane),
	})
	s.engine.emitActivity(t, db.Activity{
		NodeID: &intent.ID, Worker: lane, Kind: "system",
		Summary: fmt.Sprintf("Claimed intent #%d (external driver %s).", intent.ID, lane),
	})
	out := map[string]any{
		"intent":     intent,
		"worker":     lane,
		"claimed_at": claimedAt.UTC().Format(time.RFC3339),
		"workers":    s.driverLaneCount(),
	}
	s.attachClaimContext(workCtx, t, intent, lane, out)
	writeJSON(w, 200, out)
}

func (s *Server) driverFinish(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalWorkers(w, r)
	if !ok {
		return
	}
	var req struct {
		State    string `json:"state"`
		Reason   string `json:"reason"`
		Worker   string `json:"worker"`
		IntentID int64  `json:"intent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	state := strings.TrimSpace(req.State)
	if state == "" {
		state = "done"
	}
	switch state {
	case "done", "blocked", "exhausted", "stopped", "open":
	default:
		writeErr(w, 400, "state must be done, blocked, exhausted, stopped or open")
		return
	}
	sess, err := s.resolveDriverLane(t.ID, req.Worker, req.IntentID)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	if sess == nil {
		writeErr(w, 409, "no claimed intent")
		return
	}
	sess.mu.Lock()
	intent, token, lane := sess.intent, sess.token, sess.worker
	previews := append([]string{}, sess.previews...)
	wroteBack := sess.wroteBack
	sess.mu.Unlock()
	if intent == nil || token == "" {
		s.takeDriverLane(t.ID, lane)
		writeErr(w, 409, "no claimed intent")
		return
	}
	autoFact := int64(0)
	if state != "open" && !s.intentHasWriteback(t, intent.ID, wroteBack) {
		id, werr := s.writeDriverCheckpoint(t, intent, lane, state, req.Reason, previews)
		if werr != nil {
			writeErr(w, 409, "write-back required before finish: "+werr.Error())
			return
		}
		autoFact = id
		s.pushDriverEvent(t, driverEvent{
			Kind: "writeback_missing", Worker: lane, IntentID: intent.ID,
			Summary: fmt.Sprintf("Intent #%d finished as %s with no record_fact/report_finding; wrote checkpoint fact #%d.", intent.ID, state, id),
		})
	}
	if state == "blocked" && strings.TrimSpace(req.Reason) != "" {
		err = t.Store.SettleIntentClaimBlocked(intent.ID, token, req.Reason)
	} else {
		err = t.Store.SettleIntentClaim(intent.ID, token, state)
	}
	if taken := s.takeDriverLane(t.ID, lane); taken != nil {
		taken.release()
	}
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	if sg := s.engine.statefulGuardForTask(t); sg != nil {
		sg.ReleaseIntent(t.ID, intent.ID)
	}
	s.engine.emitActivity(t, db.Activity{
		NodeID: &intent.ID, Worker: lane, Kind: "result",
		Summary: fmt.Sprintf("Finished intent #%d as %s", intent.ID, state),
		Detail:  req.Reason,
	})
	t.NotifyDone(intent.ID)
	s.pushDriverEvent(t, driverEvent{
		Kind: "intent_finished", Worker: lane, IntentID: intent.ID,
		Summary: fmt.Sprintf("Intent #%d finished as %s on %s.", intent.ID, state, lane),
	})
	if t.Store != nil {
		if frontier, ferr := t.Store.ReadyFrontier(50); ferr == nil && len(frontier) > 0 {
			s.pushDriverEvent(t, driverEvent{
				Kind: "frontier_ready", IntentID: frontier[0].ID,
				Summary: fmt.Sprintf("%d intent(s) ready to claim.", len(frontier)),
			})
		}
	}
	out := map[string]any{"intent_id": intent.ID, "state": state, "worker": lane}
	if autoFact > 0 {
		out["checkpoint_fact_id"] = autoFact
	}
	writeJSON(w, 200, out)
}

func (s *Server) driverCall(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalTask(w, r)
	if !ok {
		return
	}
	if err := s.driverReady(t); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	var req struct {
		Tool     string          `json:"tool"`
		Input    json.RawMessage `json:"input"`
		Worker   string          `json:"worker"`
		IntentID int64           `json:"intent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	toolName := strings.TrimSpace(req.Tool)
	if toolName == "" {
		writeErr(w, 400, "tool is required")
		return
	}
	if len(req.Input) == 0 {
		req.Input = json.RawMessage(`{}`)
	}

	var sess *externalDriverSession
	var err error
	if strings.TrimSpace(req.Worker) == "" && req.IntentID == 0 && agent.ExternalDriverUnclaimed(toolName) {
		sess = nil
	} else {
		sess, err = s.resolveDriverLane(t.ID, req.Worker, req.IntentID)
		if err != nil {
			writeErr(w, 409, err.Error())
			return
		}
	}
	var intent *db.Node
	lane := "planner"
	if sess != nil {
		sess.mu.Lock()
		intent = sess.intent
		lane = sess.worker
		if sess.ctx != nil && sess.ctx.Err() != nil {
			sess.mu.Unlock()
			s.releaseDriverLaneIf(t.ID, lane, sess)
			writeErr(w, 409, "claimed intent lease ended")
			return
		}
		sess.mu.Unlock()
	}
	if intent == nil && !agent.ExternalDriverUnclaimed(toolName) {
		writeErr(w, 409, "claim an intent before calling "+toolName)
		return
	}

	workCtx, cancel, err := s.driverWorkContext(r.Context(), t, sess, intent)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	defer cancel()

	workerName := externalDriverOwner
	if sess != nil && sess.worker != "" {
		workerName = sess.worker
	}
	rt, err := s.assembleDriverTools(workCtx, t, intent, workerName)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if rt.Cleanup != nil {
		defer rt.Cleanup()
	}
	tool, ok := rt.ByName[toolName]
	if !ok {
		writeErr(w, 404, "unknown tool: "+toolName)
		return
	}

	input := []byte(req.Input)
	workCtx = intercept.WithCall(workCtx, toolName, input)
	if t.Guard != nil {
		block, msg, updated := t.Guard.Hooks().PreToolUse(workCtx, toolName, input)
		if block {
			var blockedNode *int64
			if intent != nil {
				id := intent.ID
				blockedNode = &id
			}
			s.emitExternalDriverTool(t, blockedNode, lane, toolName, input, "blocked: "+msg, true)
			writeJSON(w, 200, map[string]any{"tool": toolName, "is_error": true, "blocked": true, "output": msg, "worker": lane})
			return
		}
		if len(updated) > 0 {
			input = updated
		}
	}

	tc := &actool.ToolContext{WorkingDir: rt.WorkingDir, Env: rt.BashEnv}
	res, callErr := tool.Call(workCtx, input, tc)
	output := res.Flatten()
	isError := res.IsError || callErr != nil
	if callErr != nil && output == "" {
		output = callErr.Error()
	}
	if t.Guard != nil {
		t.Guard.Hooks().PostToolUse(workCtx, toolName, input, []byte(strconv.Quote(output)), isError)
	}
	nodeID := (*int64)(nil)
	if intent != nil {
		id := intent.ID
		nodeID = &id
	}
	worker := lane
	if intent == nil {
		worker = "planner"
	}
	s.emitExternalDriverTool(t, nodeID, worker, toolName, input, output, isError)

	writebackRequired := false
	if sess != nil && intent != nil {
		sess.mu.Lock()
		if isWritebackTool(toolName) && !isError {
			sess.wroteBack = true
		} else if !agent.ExternalDriverReadOnly(toolName) && !tool.IsReadOnly(nil) {
			sess.execCalls++
			sess.previews = append(sess.previews, toolName+": "+preview(output, driverWritebackPreview))
			if len(sess.previews) > driverAutoCheckpointMax {
				sess.previews = sess.previews[len(sess.previews)-driverAutoCheckpointMax:]
			}
		}
		writebackRequired = !sess.wroteBack && sess.execCalls > 0 && !s.intentHasWriteback(t, intent.ID, sess.wroteBack)
		notify := writebackRequired && !sess.writebackNotified
		if notify {
			sess.writebackNotified = true
		}
		sess.mu.Unlock()
		if notify {
			s.pushDriverEvent(t, driverEvent{
				Kind: "writeback_required", Worker: lane, IntentID: intent.ID,
				Summary: fmt.Sprintf("Intent #%d on %s has tool results and no fact yet. Call record_fact or report_finding before finish.", intent.ID, lane),
			})
		}
	}
	if toolName == "add_intent" && !isError {
		s.pushDriverEvent(t, driverEvent{
			Kind: "frontier_ready", Summary: "New intent added to the frontier.",
		})
		t.Notify()
	}

	resp := map[string]any{
		"tool":     toolName,
		"is_error": isError,
		"output":   output,
		"worker":   worker,
	}
	if intent != nil {
		resp["intent_id"] = intent.ID
	}
	if writebackRequired {
		resp["writeback_required"] = true
		resp["writeback_hint"] = "Call record_fact or report_finding with this intent_id before driver_finish."
	}
	if sess != nil && intent != nil {
		sess.mu.Lock()
		needPrompt := !sess.promptSent
		if needPrompt {
			sess.promptSent = true
		}
		sess.mu.Unlock()
		if needPrompt {
			s.attachClaimContext(workCtx, t, intent, lane, resp)
		}
	}
	writeJSON(w, 200, resp)
}

func (s *Server) driverWorkContext(reqCtx context.Context, t *Task, sess *externalDriverSession, intent *db.Node) (context.Context, context.CancelFunc, error) {
	base := s.engine.execContextFor(s.ctx, t.ID)
	if sess != nil && sess.ctx != nil {
		base = sess.ctx
	}
	if base.Err() != nil {
		return nil, func() {}, fmt.Errorf("task is not running")
	}
	workCtx, cancel := context.WithCancel(base)
	go func() {
		select {
		case <-reqCtx.Done():
			cancel()
		case <-workCtx.Done():
		}
	}()
	intentID := int64(0)
	label := externalDriverOwner
	if sess != nil && sess.worker != "" {
		label = sess.worker
	}
	if intent != nil {
		intentID = intent.ID
		label = fmt.Sprintf("%s · #%d", label, intent.ID)
	}
	taskEmit := func(a db.Activity) {
		if intentID > 0 {
			nid := intentID
			a.NodeID = &nid
		}
		if sess != nil && sess.worker != "" {
			a.Worker = sess.worker
		} else {
			a.Worker = externalDriverOwner
		}
		s.engine.emitActivity(t, a)
	}
	workCtx = intercept.WithTaskContext(workCtx, t.ID, label, taskEmit)
	workCtx = intercept.WithTargetScope(workCtx, t.targetScope(intercept.DefaultTargetWaitBound))
	workCtx = s.m.withJepaAdvisor(workCtx, t.ID)
	workCtx = s.engine.withTaskSandbox(workCtx, t.ID)
	if sg := s.engine.statefulGuardForTask(t); sg != nil {
		workCtx = intercept.WithStatefulGuard(workCtx, sg)
		if intent != nil {
			workCtx = intercept.WithStatefulActorSummary(workCtx, t.ID, intent.ID, intentSummaryOf(intent))
		}
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	workCtx = agent.WithRunInfo(workCtx, agent.RunInfo{TaskID: taskID, ExplorationID: t.ExpID, IntentID: intentID})
	if s.m != nil && s.m.TrafficEnabled() {
		workCtx = agent.WithWireRuntime(workCtx, liveWireRuntime{s: s})
	}
	return workCtx, cancel, nil
}

func (s *Server) assembleDriverTools(ctx context.Context, t *Task, intent *db.Node, workerName string) (*agent.ExternalDriverRuntime, error) {
	if s.m == nil {
		return nil, fmt.Errorf("manager unavailable")
	}
	taskID, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil {
		return nil, err
	}
	if workerName == "" {
		workerName = externalDriverOwner
	}
	var enrich agent.EnrichTrigger
	if e := s.m.Enrich(); e != nil {
		enrich = e
	}
	return agent.AssembleExternalDriverTools(ctx, agent.ExternalDriverOpts{
		WorkDir:       s.m.dir,
		TaskID:        taskID,
		Intent:        intent,
		Assets:        s.m.Assets(),
		Store:         t.Store,
		ProxyAddr:     s.m.ProxyAddr(),
		ProxyCACert:   s.m.ProxyCACert(),
		Finding:       s.taskFindingRecorder(),
		Enrich:        enrich,
		NotifyFinding: t.NotifyFinding,
		Notify:        t.Notify,
		WorkerName:    workerName,
	}), nil
}

func (s *Server) intentHasWriteback(t *Task, intentID int64, wroteBack bool) bool {
	if wroteBack {
		return true
	}
	if t == nil || t.Store == nil || intentID <= 0 {
		return false
	}
	if facts, err := t.Store.FactsYielded(intentID); err == nil && len(facts) > 0 {
		return true
	}
	if findings, err := t.Store.NodesYielded(intentID, db.KindFinding); err == nil && len(findings) > 0 {
		return true
	}
	return false
}

func (s *Server) writeDriverCheckpoint(t *Task, intent *db.Node, lane, state, reason string, previews []string) (int64, error) {
	if t == nil || t.Store == nil || intent == nil {
		return 0, fmt.Errorf("task store unavailable")
	}
	detail := strings.TrimSpace(reason)
	if len(previews) > 0 {
		if detail != "" {
			detail += "\n"
		}
		detail += strings.Join(previews, "\n")
	}
	if detail == "" {
		detail = "No tool output was captured for this intent."
	}
	id, err := t.Store.AddNode(db.KindFact, map[string]any{
		"subtype":    "auto_checkpoint",
		"summary":    fmt.Sprintf("Automatic checkpoint of intent #%d on %s, finished as %s without an explicit fact", intent.ID, lane, state),
		"detail":     detail,
		"outcome":    "incomplete",
		"checkpoint": detail,
		"source":     "inference",
		"provenance": "unverified",
		"confidence": "inferred",
	}, 5, "confirmed", "system", nil)
	if err != nil {
		return 0, err
	}
	if err := t.Store.Link(intent.ID, db.RelYields, id); err != nil {
		return id, err
	}
	s.engine.emitActivity(t, db.Activity{
		NodeID: &intent.ID, Worker: lane, Kind: "text",
		Summary: fmt.Sprintf("Wrote automatic checkpoint fact #%d for intent #%d.", id, intent.ID),
	})
	return id, nil
}

func (s *Server) pushDriverEvent(t *Task, ev driverEvent) {
	if s == nil || t == nil {
		return
	}
	ev.TaskID = t.ID
	if ev.At == "" {
		ev.At = time.Now().UTC().Format(time.RFC3339)
	}
	v, _ := s.driverEvents.LoadOrStore(t.ID, &driverEventQueue{})
	q := v.(*driverEventQueue)
	q.mu.Lock()
	q.events = append(q.events, ev)
	if len(q.events) > driverEventQueueMax {
		q.events = q.events[len(q.events)-driverEventQueueMax:]
	}
	q.mu.Unlock()
	s.engine.emitActivity(t, db.Activity{
		Worker: "system", Kind: "text",
		Summary: ev.Summary,
	})
}

func (s *Server) peekDriverEvents(taskID string) []driverEvent {
	v, ok := s.driverEvents.Load(taskID)
	if !ok {
		return []driverEvent{}
	}
	q := v.(*driverEventQueue)
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]driverEvent, len(q.events))
	copy(out, q.events)
	return out
}

func (s *Server) drainDriverEvents(taskID string) []driverEvent {
	v, ok := s.driverEvents.Load(taskID)
	if !ok {
		return []driverEvent{}
	}
	q := v.(*driverEventQueue)
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.events
	q.events = nil
	if out == nil {
		return []driverEvent{}
	}
	return out
}

func (s *Server) driverEventsPoll(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalTask(w, r)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{
		"task_id": t.ID,
		"events":  s.drainDriverEvents(t.ID),
	})
}

func (s *Server) releaseDriverLaneIf(taskID, worker string, want *externalDriverSession) {
	pool := s.driverPool(taskID)
	pool.mu.Lock()
	cur := pool.lanes[worker]
	if cur != want {
		pool.mu.Unlock()
		return
	}
	delete(pool.lanes, worker)
	pool.mu.Unlock()
	s.settleReleasedLane(taskID, cur)
}

func (s *Server) settleReleasedLane(taskID string, sess *externalDriverSession) {
	if sess == nil {
		return
	}
	sess.mu.Lock()
	intent, token := sess.intent, sess.token
	sess.mu.Unlock()
	sess.release()
	if intent == nil || token == "" || s.m == nil {
		return
	}
	t, ok := s.m.Task(taskID)
	if !ok || t.Store == nil {
		return
	}
	if err := t.Store.SettleIntentClaim(intent.ID, token, "open"); err != nil {
		log.Printf("[driver] task %s release intent #%d: %v", taskID, intent.ID, err)
	}
}

// releaseExternalDriver drops every live claim when a task is paused or deleted
// and returns the claimed intents to the frontier.
func (s *Server) releaseExternalDriver(taskID string) {
	if s == nil {
		return
	}
	if v, ok := s.driverSessions.LoadAndDelete(taskID); ok {
		pool := v.(*externalDriverPool)
		pool.mu.Lock()
		lanes := pool.lanes
		pool.lanes = map[string]*externalDriverSession{}
		pool.mu.Unlock()
		for _, sess := range lanes {
			s.settleReleasedLane(taskID, sess)
		}
	}
	s.cancelExternalPlanner(taskID, fmt.Errorf("external planner cancelled"))
}

func (s *Server) attachClaimContext(ctx context.Context, t *Task, intent *db.Node, lane string, out map[string]any) {
	if s == nil || t == nil || intent == nil || out == nil {
		return
	}
	dataDir := ""
	proxy, ca := "", ""
	if s.m != nil {
		dataDir = s.m.dir
		proxy, ca = s.m.ProxyAddr(), s.m.ProxyCACert()
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	runDir := agent.EnsureRunDir(dataDir, taskID, intent.ID)
	prompt := agent.WorkerPrompt(proxy, ca, dataDir, runDir)
	if t.Store != nil {
		constraints := agent.ConstraintPrompt(t.Store)
		prompt += constraints
		if strings.TrimSpace(constraints) != "" {
			out["constraints"] = constraints
		}
	}
	prompt += agent.IntentTaskPrompt(intent)
	out["worker_prompt"] = prompt

	rt, err := s.assembleDriverTools(ctx, t, intent, lane)
	if err != nil || rt == nil {
		return
	}
	if rt.Cleanup != nil {
		defer rt.Cleanup()
	}
	tc := &actool.ToolContext{WorkingDir: rt.WorkingDir, Env: rt.BashEnv}
	if tool, ok := rt.ByName["get_intent_context"]; ok {
		if res, callErr := tool.Call(ctx, []byte(`{}`), tc); callErr == nil && !res.IsError {
			out["intent_context"] = strings.TrimSpace(res.Flatten())
		}
	}
	if tool, ok := rt.ByName["task_brief"]; ok {
		if res, callErr := tool.Call(ctx, []byte(`{}`), tc); callErr == nil && !res.IsError {
			out["task_brief"] = strings.TrimSpace(res.Flatten())
		}
	}
}
