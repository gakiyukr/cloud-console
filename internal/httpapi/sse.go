// 部署 SSE 輸出：progress／result／error 事件。
package httpapi

import (
	"encoding/json"
	"net/http"
)

type sseStream struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

func newSSEStream(w http.ResponseWriter) *sseStream {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)
	return &sseStream{w: w, flusher: flusher}
}

func (s *sseStream) event(name string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = s.w.Write([]byte("event: " + name + "\ndata: " + string(raw) + "\n\n"))
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

func (s *sseStream) progress(stage, message string) {
	s.event("progress", map[string]any{"stage": stage, "message": message})
}

func (s *sseStream) result(payload any) { s.event("result", payload) }

func (s *sseStream) failure(message string) { s.event("error", map[string]any{"error": message}) }
