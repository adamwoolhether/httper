package middleware

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/adamwoolhether/httper/web/mux"
)

// ReadDeadline sets the read deadline of a request with a body to now plus d,
// and panics if d is not positive. Put it before any middleware that reads the
// request body.
func ReadDeadline(d time.Duration) mux.Middleware {
	if d <= 0 {
		panic(fmt.Sprintf("middleware.ReadDeadline: d must be positive, got %v", d))
	}

	m := func(handler mux.Handler) mux.Handler {
		h := func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
			// Under HTTP/1, net/http reads the connection in the background to detect a
			// closed client, at once when there is no body, and a read deadline there
			// cancels the connection's context.
			if r.ContentLength != 0 || r.ProtoAtLeast(2, 0) {
				if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(d)); err != nil {
					return fmt.Errorf("set read deadline: %w", err)
				}
			}

			return handler(ctx, w, r)
		}

		return h
	}

	return m
}

// WriteDeadline sets the write deadline of each request to now plus d, and
// panics if d is not positive. It is safe after a body read. Under HTTP/2, set
// it before the server's WriteTimeout passes, and its expiry resets the stream.
func WriteDeadline(d time.Duration) mux.Middleware {
	if d <= 0 {
		panic(fmt.Sprintf("middleware.WriteDeadline: d must be positive, got %v", d))
	}

	m := func(handler mux.Handler) mux.Handler {
		h := func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
			if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d)); err != nil {
				return fmt.Errorf("set write deadline: %w", err)
			}

			return handler(ctx, w, r)
		}

		return h
	}

	return m
}

// ReadWriteDeadline sets the write deadline of each request, and the read
// deadline of a request with a body, to now plus d, and panics if d is not
// positive. Put it before any middleware that reads the request body.
func ReadWriteDeadline(d time.Duration) mux.Middleware {
	if d <= 0 {
		panic(fmt.Sprintf("middleware.ReadWriteDeadline: d must be positive, got %v", d))
	}

	m := func(handler mux.Handler) mux.Handler {
		h := func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
			deadline := time.Now().Add(d)
			rc := http.NewResponseController(w)

			// Under HTTP/1, net/http reads the connection in the background to detect a
			// closed client, at once when there is no body, and a read deadline there
			// cancels the connection's context.
			if r.ContentLength != 0 || r.ProtoAtLeast(2, 0) {
				if err := rc.SetReadDeadline(deadline); err != nil {
					return fmt.Errorf("set read deadline: %w", err)
				}
			}
			if err := rc.SetWriteDeadline(deadline); err != nil {
				return fmt.Errorf("set write deadline: %w", err)
			}

			return handler(ctx, w, r)
		}

		return h
	}

	return m
}
