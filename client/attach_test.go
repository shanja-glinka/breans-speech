package client

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestManagedSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "attach-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "service")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var reads, writes atomic.Int32
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			writes.Add(1)
			io.Copy(io.Discard, r.Body)
		} else if reads.Add(1) > 1 {
			io.WriteString(w, `{"version":"v0.2.0","ready":true}`)
			return
		}
		c, _, _ := w.(http.Hijacker).Hijack()
		c.Close()
	})}
	go server.Serve(l)
	defer server.Close()
	c, err := Attach(t.Context(), path, "v0.2.0")
	if err != nil || reads.Load() != 2 {
		t.Fatal(reads.Load(), err)
	}
	defer c.Close()
	if _, err = c.Submit(t.Context(), strings.NewReader("sample"), Request{}); err == nil || writes.Load() != 1 {
		t.Fatal(writes.Load(), err)
	}
	if _, err = Attach(context.Background(), path, "v0.1.0"); err == nil {
		t.Fatal("mismatched version")
	}
}
