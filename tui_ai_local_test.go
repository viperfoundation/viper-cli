package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A fake mlx_lm.server on PATH: serves /v1/models with the model it was given and answers chat completions.
const fakeMLXServer = `#!/usr/bin/env python3
import json, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
a = sys.argv; model = a[a.index("--model")+1]; port = int(a[a.index("--port")+1])
class H(BaseHTTPRequestHandler):
    def log_message(self, *x): pass
    def send(self, obj):
        b = json.dumps(obj).encode(); self.send_response(200); self.send_header("Content-Type","application/json")
        self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def do_GET(self): self.send({"data": [{"id": model}]})
    def do_POST(self):
        self.rfile.read(int(self.headers["Content-Length"])); self.send({"choices": [{"message": {"role": "assistant", "content": "pong"}}]})
HTTPServer(("127.0.0.1", port), H).serve_forever()
`

func TestLocalAIStartsServerAndStopsIt(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mlx_lm.server"), []byte(fakeMLXServer), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(dir) // viper-ai-server.log lands here
	a, lm := newLocalAIChat("test/fake-model")
	got, err := a.call([]chatTurn{{"user", "ping"}})
	if err != nil || got != "pong" {
		t.Fatalf("answer %q err %v", got, err)
	}
	pid := lm.cmd.Process.Pid
	lm.stop()
	// the process group is gone after stop (allow a moment for SIGTERM)
	for i := 0; i < 50; i++ {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("server still running after stop")
}
