package api

import (
	"net/http"
	"time"
)

// streamEvents serves the live event stream as server-sent events. A
// comment line every 15 seconds keeps idle proxies from closing it.
func (s *Server[C, U]) streamEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		problem(w, r, http.StatusInternalServerError, "Streaming is not supported here.")
		return
	}
	q := r.URL.Query()
	sub := s.cfg.Bus.Subscribe(q["type"], q.Get("subject"), 1024)
	defer sub.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case e, open := <-sub.Events():
			if !open {
				return
			}
			buf := make([]byte, 0, len(e.JSON)+len(e.Type)+len(e.ID)+32)
			buf = append(buf, "event: "...)
			buf = append(buf, e.Type...)
			buf = append(buf, "\nid: "...)
			buf = append(buf, e.ID...)
			buf = append(buf, "\ndata: "...)
			buf = append(buf, e.JSON...)
			buf = append(buf, "\n\n"...)
			if _, err := w.Write(buf); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
