package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

const (
	reconPipelineTimeoutMS = 180000
	reconKatanaMaxURLs     = 200
)

// reconPipeline runs httpx, then katana, then nuclei against one in-scope URL
// inside the task sandbox and ingests the scanner files.
func (t *ToolSet) reconPipeline() actool.CoreTool {
	const name = "recon_pipeline"
	return actool.Build(actool.Spec{
		Name: name,
		Description: "Run the recon pipeline against one in-scope http(s) URL: httpx, then katana, then nuclei, then ingest the outputs. " +
			"Writes httpx.jsonl, katana.jsonl and nuclei.jsonl in the working directory. Nuclei results are ingested as facts, not findings: verify before reporting. " +
			"Returns per-stage status and ingest counts.",
		Schema: obj(map[string]any{
			"url":         str("in-scope http or https URL to recon"),
			"skip_nuclei": map[string]any{"type": "boolean", "description": "skip the nuclei stage"},
			"timeout_ms":  intp("per-stage timeout in milliseconds (default 180000)"),
		}, "url"),
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision { return acperm.Allowed() },
		Run: func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			return t.needExploration(name, func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
				return t.runReconPipeline(ctx, in, tc)
			})(ctx, in)
		},
	})
}

func (t *ToolSet) runReconPipeline(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	var a struct {
		URL        string `json:"url"`
		SkipNuclei bool   `json:"skip_nuclei"`
		TimeoutMS  int    `json:"timeout_ms"`
	}
	if err := json.Unmarshal(in, &a); err != nil {
		return actool.Errorf("invalid input: " + err.Error()), nil
	}
	target, err := normalizeReconURL(a.URL)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	timeout := a.TimeoutMS
	if timeout <= 0 {
		timeout = reconPipelineTimeoutMS
	}
	workDir := ""
	var env []string
	if tc != nil {
		workDir = tc.WorkingDir
		env = tc.Env
	}
	if workDir == "" {
		workDir = t.workBase
	}
	if workDir == "" {
		return actool.Errorf("recon_pipeline needs a working directory"), nil
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return actool.Errorf("working directory: " + err.Error()), nil
	}

	out := map[string]any{"url": target, "stages": map[string]any{}}
	stages := out["stages"].(map[string]any)

	httpxPath := filepath.Join(workDir, "httpx.jsonl")
	stages["httpx"] = t.runReconStage(ctx, workDir, env, timeout, []string{
		"httpx", "-u", target, "-json", "-o", "httpx.jsonl", "-silent", "-duc",
	}, httpxPath)
	if fileExists(httpxPath) {
		if ingested, ierr := t.ingestReconFile(ctx, tc, "httpx-jsonl", "httpx.jsonl"); ierr != nil {
			stages["httpx_ingest_error"] = ierr.Error()
		} else {
			out["httpx_ingest"] = ingested
		}
	}

	katanaPath := filepath.Join(workDir, "katana.jsonl")
	stages["katana"] = t.runReconStage(ctx, workDir, env, timeout, []string{
		"katana", "-u", target, "-jsonl", "-o", "katana.jsonl", "-silent",
	}, katanaPath)
	if urls := katanaURLs(katanaPath); len(urls) > 0 {
		assets := make([]map[string]any, 0, len(urls))
		for _, u := range urls {
			assets = append(assets, map[string]any{"type": "endpoint", "url": u, "method": "GET"})
		}
		raw, _ := json.Marshal(map[string]any{"assets": assets})
		if r, err := t.insertAssets().Call(ctx, raw, nil); err != nil || r.IsError {
			msg := r.Flatten()
			if err != nil && msg == "" {
				msg = err.Error()
			}
			stages["katana_ingest_error"] = msg
		} else {
			out["katana_urls"] = len(urls)
		}
	}

	if !a.SkipNuclei {
		nucleiPath := filepath.Join(workDir, "nuclei.jsonl")
		stages["nuclei"] = t.runReconStage(ctx, workDir, env, timeout, []string{
			"nuclei", "-u", target, "-jsonl", "-o", "nuclei.jsonl", "-silent", "-duc",
		}, nucleiPath)
		if fileExists(nucleiPath) {
			if ingested, ierr := t.ingestReconFile(ctx, tc, "nuclei-jsonl", "nuclei.jsonl"); ierr != nil {
				stages["nuclei_ingest_error"] = ierr.Error()
			} else {
				out["nuclei_ingest"] = ingested
			}
		}
	}
	return jsonResult(out)
}

func (t *ToolSet) runReconStage(ctx context.Context, workDir string, env []string, timeout int, argv []string, outPath string) map[string]any {
	stage := map[string]any{"argv": argv}
	resp, err := ExecInSandbox(ctx, argv, workDir, timeout, env)
	if err != nil {
		stage["ok"] = false
		stage["error"] = err.Error()
		return stage
	}
	stage["ok"] = resp.ExitCode == 0
	stage["exit_code"] = resp.ExitCode
	if resp.Stdout != "" {
		stage["stdout"] = previewRecon(resp.Stdout)
	}
	if resp.Stderr != "" {
		stage["stderr"] = previewRecon(resp.Stderr)
	}
	stage["output"] = fileExists(outPath)
	return stage
}

func (t *ToolSet) ingestReconFile(ctx context.Context, tc *actool.ToolContext, format, path string) (any, error) {
	raw, _ := json.Marshal(map[string]any{"format": format, "path": path})
	res, err := t.runScanIngest(ctx, raw, tc)
	if err != nil {
		return nil, err
	}
	if res.IsError {
		return nil, fmt.Errorf("%s", res.Flatten())
	}
	var parsed any
	if json.Unmarshal([]byte(res.Flatten()), &parsed) == nil {
		return parsed, nil
	}
	return res.Flatten(), nil
}

func normalizeReconURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("url must be an http or https URL")
	}
	return u.String(), nil
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func previewRecon(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}

func katanaURLs(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	seen := map[string]bool{}
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var row map[string]any
		if json.Unmarshal(sc.Bytes(), &row) != nil {
			continue
		}
		u := katanaURL(row)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
		if len(out) >= reconKatanaMaxURLs {
			break
		}
	}
	return out
}

func katanaURL(row map[string]any) string {
	if u, _ := row["url"].(string); strings.TrimSpace(u) != "" {
		return strings.TrimSpace(u)
	}
	if req, _ := row["request"].(map[string]any); req != nil {
		if u, _ := req["endpoint"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
		if u, _ := req["url"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	return ""
}
