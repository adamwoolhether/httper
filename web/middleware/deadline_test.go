package middleware_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/adamwoolhether/httper/web/middleware"
	"github.com/adamwoolhether/httper/web/mux"
)

var deadlines = map[string]func(time.Duration) mux.Middleware{
	"ReadDeadline":      middleware.ReadDeadline,
	"WriteDeadline":     middleware.WriteDeadline,
	"ReadWriteDeadline": middleware.ReadWriteDeadline,
}

func TestDeadline_Write(t *testing.T) {
	tests := map[string]struct {
		mw      func(time.Duration) mux.Middleware
		d       time.Duration
		wait    time.Duration
		wantErr error
	}{
		"WriteDeadline, write before deadline":     {mw: middleware.WriteDeadline, d: time.Minute},
		"WriteDeadline, write after deadline":      {mw: middleware.WriteDeadline, d: 50 * time.Millisecond, wait: 250 * time.Millisecond, wantErr: os.ErrDeadlineExceeded},
		"ReadWriteDeadline, write before deadline": {mw: middleware.ReadWriteDeadline, d: time.Minute},
		"ReadWriteDeadline, write after deadline":  {mw: middleware.ReadWriteDeadline, d: 50 * time.Millisecond, wait: 250 * time.Millisecond, wantErr: os.ErrDeadlineExceeded},
		"ReadDeadline, write after deadline":       {mw: middleware.ReadDeadline, d: 50 * time.Millisecond, wait: 250 * time.Millisecond},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			writeErr := make(chan error, 1)
			handler := tc.mw(tc.d)(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
				time.Sleep(tc.wait)
				w.Write([]byte("late"))
				err := http.NewResponseController(w).Flush()
				writeErr <- err
				return err
			})

			srv := httptest.NewServer(serve(t, handler))
			defer srv.Close()

			if resp, err := srv.Client().Post(srv.URL, "text/plain", strings.NewReader("body")); err == nil {
				resp.Body.Close()
			}

			select {
			case err := <-writeErr:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("write error = %v, want %v", err, tc.wantErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("handler did not write")
			}
		})
	}
}

func TestDeadline_ReadBody(t *testing.T) {
	// Each client declares a body and never sends it. The HTTP/2 client sends HEADERS
	// for POST / with content-length: 0 and leaves the stream open, as for trailers.
	http1Post := "POST / HTTP/1.1\r\nHost: example.com\r\nContent-Length: 4\r\n\r\n"
	http2Post := "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n" + "\x00\x00\x00\x04\x00\x00\x00\x00\x00" +
		"\x00\x00\x09\x01\x04\x00\x00\x00\x01" + "\x83\x86\x84\x41\x01x\x5c\x01" + "0"

	tests := map[string]struct {
		mw      func(time.Duration) mux.Middleware
		request string
	}{
		"ReadDeadline, HTTP1":      {mw: middleware.ReadDeadline, request: http1Post},
		"ReadWriteDeadline, HTTP1": {mw: middleware.ReadWriteDeadline, request: http1Post},
		"ReadDeadline, HTTP2":      {mw: middleware.ReadDeadline, request: http2Post},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			readErr := make(chan error, 1)
			handler := tc.mw(50 * time.Millisecond)(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
				_, err := io.ReadAll(r.Body)
				readErr <- err
				return err
			})

			srv := httptest.NewUnstartedServer(serve(t, handler))
			srv.Config.Protocols = new(http.Protocols)
			srv.Config.Protocols.SetHTTP1(true)
			srv.Config.Protocols.SetUnencryptedHTTP2(true)
			srv.Start()
			defer srv.Close()

			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()

			if _, err := io.WriteString(conn, tc.request); err != nil {
				t.Fatalf("write request: %v", err)
			}

			select {
			case err := <-readErr:
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("read error = %v, want %v", err, os.ErrDeadlineExceeded)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("body read did not end at the deadline")
			}
		})
	}
}

func TestDeadline_AfterBodyReadHTTP1(t *testing.T) {
	tests := map[string]struct {
		mw         func(time.Duration) mux.Middleware
		wantCtxErr error
	}{
		"WriteDeadline keeps the context":       {mw: middleware.WriteDeadline},
		"ReadWriteDeadline cancels the context": {mw: middleware.ReadWriteDeadline, wantCtxErr: context.Canceled},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctxErr := make(chan error, 1)
			writeErr := make(chan error, 1)
			handler := tc.mw(50 * time.Millisecond)(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
				time.Sleep(250 * time.Millisecond)
				ctxErr <- ctx.Err()

				w.Write([]byte("late"))
				err := http.NewResponseController(w).Flush()
				writeErr <- err
				return err
			})

			readBody := func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
				if _, err := io.ReadAll(r.Body); err != nil {
					return err
				}
				return handler(ctx, w, r)
			}

			srv := httptest.NewServer(serve(t, readBody))
			defer srv.Close()

			if resp, err := srv.Client().Post(srv.URL, "text/plain", strings.NewReader("body")); err == nil {
				resp.Body.Close()
			}

			select {
			case err := <-ctxErr:
				if !errors.Is(err, tc.wantCtxErr) {
					t.Fatalf("context error = %v, want %v", err, tc.wantCtxErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("handler did not end")
			}
			if err := <-writeErr; !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("write error = %v, want %v", err, os.ErrDeadlineExceeded)
			}
		})
	}
}

func TestDeadline_NoBodyKeepsConnection(t *testing.T) {
	for name, mw := range deadlines {
		t.Run(name, func(t *testing.T) {
			slowDone := make(chan struct{})
			slow := mw(50 * time.Millisecond)(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
				defer close(slowDone)

				w.Header().Set("Content-Length", "2")
				w.Write([]byte("ok"))
				if err := http.NewResponseController(w).Flush(); err != nil {
					return err
				}

				time.Sleep(150 * time.Millisecond)
				return nil
			})

			nextErr := make(chan error, 1)
			routes := http.NewServeMux()
			routes.Handle("GET /slow", serve(t, slow))
			routes.HandleFunc("GET /next", func(w http.ResponseWriter, r *http.Request) {
				nextErr <- r.Context().Err()
			})

			srv := httptest.NewServer(routes)
			defer srv.Close()

			if _, err := fetch(srv.Client(), srv.URL+"/slow", nil); err != nil {
				t.Fatalf("get /slow: %v", err)
			}
			<-slowDone

			var reused bool
			trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused }}
			if _, err := fetch(srv.Client(), srv.URL+"/next", trace); err != nil {
				t.Fatalf("get /next: %v", err)
			}

			if !reused {
				t.Fatal("second request did not reuse the connection")
			}
			if err := <-nextErr; err != nil {
				t.Fatalf("next request context error = %v, want nil", err)
			}
		})
	}
}

func TestDeadline_NotSupported(t *testing.T) {
	tests := map[string]struct {
		mw            func(time.Duration) mux.Middleware
		writeDeadline bool
		http2         bool
		contentLength int64
		wantErr       error
		wantCalled    bool
	}{
		"WriteDeadline, no deadlines": {
			mw:      middleware.WriteDeadline,
			wantErr: http.ErrNotSupported,
		},
		"WriteDeadline, no read deadline, with body": {
			mw:            middleware.WriteDeadline,
			writeDeadline: true,
			contentLength: 4,
			wantCalled:    true,
		},
		"ReadDeadline, no deadlines, with body": {
			mw:            middleware.ReadDeadline,
			contentLength: 4,
			wantErr:       http.ErrNotSupported,
		},
		"ReadDeadline, no deadlines, chunked body": {
			mw:            middleware.ReadDeadline,
			contentLength: -1,
			wantErr:       http.ErrNotSupported,
		},
		"ReadDeadline, no deadlines, without body": {
			mw:         middleware.ReadDeadline,
			wantCalled: true,
		},
		"ReadWriteDeadline, no deadlines": {
			mw:      middleware.ReadWriteDeadline,
			wantErr: http.ErrNotSupported,
		},
		"ReadWriteDeadline, no read deadline, with body": {
			mw:            middleware.ReadWriteDeadline,
			writeDeadline: true,
			contentLength: 4,
			wantErr:       http.ErrNotSupported,
		},
		"ReadWriteDeadline, no read deadline, chunked body": {
			mw:            middleware.ReadWriteDeadline,
			writeDeadline: true,
			contentLength: -1,
			wantErr:       http.ErrNotSupported,
		},
		"ReadWriteDeadline, no read deadline, without body": {
			mw:            middleware.ReadWriteDeadline,
			writeDeadline: true,
			wantCalled:    true,
		},
		"ReadWriteDeadline, no read deadline, HTTP2 without body": {
			mw:            middleware.ReadWriteDeadline,
			writeDeadline: true,
			http2:         true,
			wantErr:       http.ErrNotSupported,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			called := false
			handler := tc.mw(time.Second)(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
				called = true
				return nil
			})

			var w http.ResponseWriter = httptest.NewRecorder()
			if tc.writeDeadline {
				w = writeDeadlineOnly{httptest.NewRecorder()}
			}

			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.ContentLength = tc.contentLength
			if tc.http2 {
				r.ProtoMajor, r.ProtoMinor = 2, 0
			}

			if err := handler(r.Context(), w, r); !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if called != tc.wantCalled {
				t.Fatalf("handler called = %t, want %t", called, tc.wantCalled)
			}
		})
	}
}

func TestDeadline_NotPositive(t *testing.T) {
	for name, mw := range deadlines {
		for _, d := range []time.Duration{0, -time.Second} {
			t.Run(name+"/"+d.String(), func(t *testing.T) {
				defer func() {
					if recover() == nil {
						t.Fatalf("%s(%v) did not panic", name, d)
					}
				}()

				mw(d)
			})
		}
	}
}

// writeDeadlineOnly supports a write deadline but not a read deadline.
type writeDeadlineOnly struct {
	*httptest.ResponseRecorder
}

func (writeDeadlineOnly) SetWriteDeadline(time.Time) error {
	return nil
}

// serve adapts handler to an http.Handler and logs the error it returns.
func serve(t *testing.T, handler mux.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := handler(r.Context(), w, r); err != nil {
			t.Logf("handler: %v", err)
		}
	})
}

func fetch(client *http.Client, url string, trace *httptrace.ClientTrace) ([]byte, error) {
	ctx := context.Background()
	if trace != nil {
		ctx = httptrace.WithClientTrace(ctx, trace)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	return io.ReadAll(resp.Body)
}
