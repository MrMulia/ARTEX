package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/db"
)

const (
	externalDriverModelLabel = "(External)"
	externalDriverWorkerLane = "work#1" // default first lane; additional lanes are work#2…
)

// externalChatMailbox holds one main-agent turn waiting for an outside driver reply.
type externalChatMailbox struct {
	mu       sync.Mutex
	seg      int
	message  string
	answered bool
	cancel   context.CancelCauseFunc
}

// externalDriverResolution is the LLM resolution shown in Sessions for external-driver tasks.
func externalDriverResolution() taskLLMResolution {
	return taskLLMResolution{
		Name:      externalDriverModelLabel,
		Model:     "External",
		Source:    "external_driver",
		Available: true,
	}
}

func (s *Server) storeExternalChatTurn(taskID string, seg int, message string, cancel context.CancelCauseFunc) {
	s.externalChat.Store(taskID, &externalChatMailbox{
		seg:     seg,
		message: message,
		cancel:  cancel,
	})
}

func (s *Server) peekExternalChat(taskID string) (seg int, message string, ok bool) {
	v, loaded := s.externalChat.Load(taskID)
	if !loaded {
		return 0, "", false
	}
	mb := v.(*externalChatMailbox)
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if mb.message == "" || mb.answered {
		return 0, "", false
	}
	return mb.seg, mb.message, true
}

func (s *Server) clearExternalChat(taskID string) {
	s.externalChat.Delete(taskID)
}

func (s *Server) driverChatPoll(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalTask(w, r)
	if !ok {
		return
	}
	s.chatMu.Lock()
	busy := s.chatBusy[t.ID]
	s.chatMu.Unlock()
	if !busy {
		writeJSON(w, 200, s.driverPollWork(t))
		return
	}
	seg, message, pending := s.peekExternalChat(t.ID)
	out := s.driverPollWork(t)
	out["chat_busy"] = true
	if !pending {
		out["pending"] = false
		writeJSON(w, 200, out)
		return
	}
	out["pending"] = true
	out["task_id"] = t.ID
	out["seg"] = seg
	out["message"] = message
	writeJSON(w, 200, out)
}

func (s *Server) driverPollWork(t *Task) map[string]any {
	out := map[string]any{
		"pending": false,
		"events":  s.drainDriverEvents(t.ID),
	}
	if t == nil {
		return out
	}
	lanes := s.driverClaimedLanes(t.ID)
	out["claimed_lanes"] = lanes
	out["workers"] = s.driverLaneCount()
	frontierN := 0
	if t.Store != nil {
		if frontier, err := t.Store.ReadyFrontier(50); err == nil {
			frontierN = len(frontier)
		}
	}
	out["frontier_ready"] = frontierN
	writeback := false
	for _, lane := range lanes {
		if req, _ := lane["writeback_required"].(bool); req {
			writeback = true
			break
		}
	}
	out["writeback_required"] = writeback
	out["work_pending"] = frontierN > 0 || len(lanes) > 0 || writeback
	s.attachPlannerPoll(t, out)
	if pending := s.pendingDriverProposals(t.ID); len(pending) > 0 {
		out["proposals"] = pending
		out["work_pending"] = true
	}
	return out
}

func (s *Server) driverChatReply(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalPlanner(w, r)
	if !ok {
		return
	}
	var req struct {
		Message string `json:"message"`
		Kind    string `json:"kind"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	message := strings.TrimSpace(req.Message)
	if message == "" {
		writeErr(w, 400, "message is required")
		return
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = "text"
	}

	seg := 0
	var cancel context.CancelCauseFunc
	recovered := false
	if v, loaded := s.externalChat.Load(t.ID); loaded {
		mb := v.(*externalChatMailbox)
		mb.mu.Lock()
		seg = mb.seg
		cancel = mb.cancel
		mb.answered = true
		mb.mu.Unlock()
	} else {
		recovered = true
		if t.Store != nil {
			seg, _ = t.Store.CurrentMainSeg()
		}
	}

	segPtr := &seg
	s.engine.emitActivity(t, db.Activity{
		Worker: "mainagent", Kind: kind, Summary: message, MainSeg: segPtr,
	})
	s.finishTaskChat(t.ID, cancel)
	writeJSON(w, 200, map[string]any{"ok": true, "recovered": recovered})
}

func (s *Server) taskMainChatBusy(taskID string) bool {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	return s.chatBusy[taskID]
}
