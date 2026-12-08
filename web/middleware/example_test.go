package middleware_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/adamwoolhether/httper/web/errs"
	"github.com/adamwoolhether/httper/web/middleware"
	"github.com/adamwoolhether/httper/web/mux"
)

// ————————————————————————————————————————————————————————————————————
// CORS examples
// ————————————————————————————————————————————————————————————————————

func ExampleCORS() {
	cors := middleware.CORS([]string{"https://example.com"})

	handler := cors(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		fmt.Fprint(w, "ok")
		return nil
	})

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Origin", "https://example.com")

	handler(context.Background(), w, r)

	fmt.Println(w.Header().Get("Access-Control-Allow-Origin"))
	fmt.Println(w.Body.String())
	// Output:
	// https://example.com
	// ok
}

func ExampleCheckOriginFunc() {
	check := middleware.CheckOriginFunc([]string{
		"https://example.com",
		"https://*.example.org",
	})

	fmt.Println(check("https://example.com"))
	fmt.Println(check("https://sub.example.org"))
	fmt.Println(check("https://other.com"))
	// Output:
	// true
	// true
	// false
}

// ————————————————————————————————————————————————————————————————————
// CSRF examples
// ————————————————————————————————————————————————————————————————————

func ExampleCSRF() {
	csrf := middleware.CSRF("https://example.com")

	handler := csrf(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		fmt.Fprint(w, "protected")
		return nil
	})

	// Safe methods bypass CSRF checks.
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	handler(r.Context(), w, r)

	fmt.Println(w.Body.String())
	// Output: protected
}

// ————————————————————————————————————————————————————————————————————
// Request lifecycle middleware examples
// ————————————————————————————————————————————————————————————————————

func ExampleLogger() {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	logger := middleware.Logger(log)

	handler := logger(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		fmt.Fprint(w, "logged")
		return nil
	})

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/test", nil)
	handler(r.Context(), w, r)

	fmt.Println(w.Body.String())
	// Output: logged
}

func ExampleErrors() {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	errMW := middleware.Errors(log)

	handler := errMW(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		return errs.New(http.StatusNotFound, fmt.Errorf("item not found"))
	})

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	handler(r.Context(), w, r)

	fmt.Println(w.Code)
	fmt.Println(w.Body.String())
	// Output:
	// 404
	// {"code":404,"message":"item not found"}
}

func ExampleBodyLimit() {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	handler := middleware.Errors(log)(middleware.BodyLimit(4)(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		if _, err := io.ReadAll(r.Body); err != nil {
			return fmt.Errorf("read body: %w", err)
		}
		return nil
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("too long"))
	handler(r.Context(), w, r)

	fmt.Println(w.Code)
	fmt.Println(w.Body.String())
	// Output:
	// 413
	// {"code":413,"message":"request body exceeds 4 bytes"}
}

func ExampleWriteDeadline() {
	app := mux.New()

	// Over HTTP/1, the export route gets five minutes to write, whatever the
	// server's WriteTimeout.
	app.Get("/export", func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		fmt.Fprint(w, "id,name\n")
		return nil
	}, middleware.WriteDeadline(5*time.Minute))

	// httptest.ResponseRecorder does not implement SetWriteDeadline.
	srv := httptest.NewServer(app)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/export")
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	fmt.Println(resp.StatusCode)
	fmt.Print(string(body))
	// Output:
	// 200
	// id,name
}

func ExampleReadWriteDeadline() {
	app := mux.New()

	// The import route gets one minute to read the upload and write the answer,
	// if ReadWriteDeadline runs before the server's timeouts pass.
	app.Post("/import", func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return fmt.Errorf("read body: %w", err)
		}
		fmt.Fprintf(w, "imported %d bytes\n", len(body))
		return nil
	}, middleware.ReadWriteDeadline(time.Minute))

	srv := httptest.NewServer(app)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/import", "text/csv", strings.NewReader("id,name\n1,ada\n"))
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	fmt.Println(resp.StatusCode)
	fmt.Print(string(body))
	// Output:
	// 200
	// imported 14 bytes
}

func ExamplePanics() {
	panics := middleware.Panics()

	handler := panics(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		fmt.Fprint(w, "safe")
		return nil
	})

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	handler(r.Context(), w, r)

	fmt.Println(w.Body.String())
	// Output: safe
}

func ExamplePanics_report() {
	report := func(ctx context.Context, err error) {
		fmt.Println("reported:", strings.HasPrefix(err.Error(), "PANIC [boom]"))
	}

	handler := middleware.Panics(report)(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		panic("boom")
	})

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	err := handler(r.Context(), w, r)

	fmt.Println(err != nil)
	// Output:
	// reported: true
	// true
}
