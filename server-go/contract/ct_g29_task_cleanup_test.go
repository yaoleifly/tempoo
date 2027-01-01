//go:build contract

package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// G29, taskManager's startup cleanup without Node: contract.sh seeds
// tasks.json with a resumed, a running and a created task (TestCtAgentsB35's
// ct-agent-*). A fresh lazy server settles them in Go as it boots — status
// failed, the "Process terminated on app restart" failure — so the
// agents reads are Go's and Node stays down; the Node woken after loads the
// settled file and answers the list byte for byte as Go did. With
// ALMA_NODE_TASK_CLEANUP=1 the file is left to Node, and the first agents
// read wakes it. Run alone, on a fresh server:
//
//	ALMA_GO_LAZY_NODE=1 ALMA_CT_LAZY_FRESH=1 CT_RUN='^TestCtG29TaskCleanup$' sh server-go/scripts/contract.sh go
func TestCtG29TaskCleanup(t *testing.T) {
	logPath := os.Getenv("ALMA_CT_SERVER_LOG")
	if os.Getenv("ALMA_CT_SERVER") != "go" || os.Getenv("ALMA_GO_LAZY_NODE") != "1" || os.Getenv("ALMA_CT_LAZY_FRESH") != "1" ||
		os.Getenv("ALMA_NODE_GEN_LAZY_AGENTS") == "1" || logPath == "" {
		t.Skip("task cleanup: go mode, fresh lazy server, Go's agents reads on")
	}
	g21NoNode(t, logPath, "boot")
	c := newClient(t)
	tasksFile := filepath.Join(filepath.Dir(os.Getenv("ALMA_CT_DATA")), ".config", "alma", "tasks", "tasks.json")

	if os.Getenv("ALMA_NODE_TASK_CLEANUP") == "1" {
		c.get("/api/agents").Want(200)
		if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), "[GoLazy] wake") {
			t.Fatal("kill switch: the cut-off tasks did not leave the agents read to Node")
		}
		return
	}

	b, err := os.ReadFile(tasksFile)
	if err != nil {
		t.Fatal(err)
	}
	var recs []map[string]any
	if err := json.Unmarshal(b, &recs); err != nil {
		t.Fatalf("tasks.json: %v\n%s", err, b)
	}
	byID := map[string]map[string]any{}
	for _, r := range recs {
		id, _ := r["id"].(string)
		byID[id] = r
		if st := r["status"]; st == "running" || st == "created" || st == "resumed" {
			t.Errorf("%s still %v", id, st)
		}
	}
	for _, id := range []string{"ct-agent-resumed", "ct-agent-running", "ct-agent-created"} {
		r := byID[id]
		res, _ := r["result"].(map[string]any)
		if r == nil || r["status"] != "failed" || res["success"] != false || res["error"] != "Process terminated on app restart" || res["result"] != "" {
			t.Errorf("%s = %v", id, r)
		}
	}
	if byID["ct-agent-done"] == nil || byID["ct-agent-odd"]["status"] != "paused" {
		t.Errorf("the settled records must stay: %v", byID)
	}
	if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), "[TaskManager] Cleaned up 3 zombie tasks from previous session") {
		t.Error("no cleanup log line")
	}

	goList := string(c.get("/api/agents").Want(200).Body)
	goTask := string(c.get("/api/agents/tasks/ct-agent-running").Want(200).Body)
	g21NoNode(t, logPath, "the agents reads")

	ctG22WakeNode(c)
	if nodeList := string(c.get("/api/agents").Want(200).Body); nodeList != goList {
		t.Errorf("GET /api/agents:\n go   %s\n node %s", goList, nodeList)
	}
	if nodeTask := string(c.get("/api/agents/tasks/ct-agent-running").Want(200).Body); nodeTask != goTask {
		t.Errorf("GET /api/agents/tasks/ct-agent-running:\n go   %s\n node %s", goTask, nodeTask)
	}
	if b, _ := os.ReadFile(logPath); strings.Count(string(b), "zombie tasks from previous session") != 1 {
		t.Error("the woken Node settled the tasks again")
	}
}
