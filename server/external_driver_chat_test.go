package server

import (
	"strings"
	"testing"
	"time"
)

func TestExternalDriverChatPollReply(t *testing.T) {
	g := newLiveGateServer(t)
	code, body := g.do(t, "POST", "/api/tasks", `{"description":"chat bridge","goal":"`+gateTestGoal+`","driver":"external"}`)
	if code != 201 {
		t.Fatalf("create: %d %v", code, body)
	}
	id, _ := body["id"].(string)
	g.cleanupTask(t, id)

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver", "")
		if code == 200 {
			if started, _ := body["started"].(bool); started {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}

	code, body = g.do(t, "POST", "/api/chat?task="+id, `{"message":"hello from sessions"}`)
	if code != 202 || body["mode"] != "external" {
		t.Fatalf("chat: %d %v, want 202 external", code, body)
	}

	code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver/chat", "")
	if code != 200 || body["pending"] != true {
		t.Fatalf("poll: %d %v", code, body)
	}
	if msg, _ := body["message"].(string); !strings.Contains(msg, "hello") {
		t.Fatalf("poll message = %v", body["message"])
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/chat", `{"message":"hello from external driver"}`)
	if code != 200 || body["ok"] != true {
		t.Fatalf("reply: %d %v", code, body)
	}

	code, body = g.do(t, "GET", "/api/tasks/"+id+"/chat/status", "")
	if code != 200 || body["running"] != false {
		t.Fatalf("chat status after reply: %d %v", code, body)
	}

	code, body = g.do(t, "GET", "/api/tasks/"+id+"/llm/resolution", "")
	if code != 200 {
		t.Fatalf("resolution: %d %v", code, body)
	}
	for _, role := range []string{"mainagent", "worker"} {
		resolved, _ := body[role].(map[string]any)
		if resolved["name"] != externalDriverModelLabel {
			t.Fatalf("%s name = %v, want %q", role, resolved["name"], externalDriverModelLabel)
		}
	}
	planner, _ := body["planner"].(map[string]any)
	if planner["name"] != externalDriverModelLabel {
		t.Fatalf("planner name = %v, want %q", planner["name"], externalDriverModelLabel)
	}
}
