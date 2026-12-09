//go:build darwin || linux || windows

package p3_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/wasiip"
	"github.com/wago-org/wasi/p3"
)

type p3WASIResponse struct {
	Status   int               `json:"status"`
	Headers  map[string]string `json:"headers"`
	Body     string            `json:"body"`
	Chunks   []string          `json:"chunks"`
	Trailers map[string]string `json:"trailers"`
}

type p3WASIOperation struct {
	Type     string            `json:"type"`
	Args     []string          `json:"args"`
	Env      map[string]string `json:"env"`
	ExitCode int               `json:"exit_code"`
	Method   string            `json:"method"`
	Path     string            `json:"path"`
	Headers  map[string]string `json:"headers"`
	Body     string            `json:"body"`
	Response p3WASIResponse    `json:"response"`
	ID       string            `json:"id"`
	Payload  string            `json:"payload"`
	Protocol string            `json:"protocol_type"`
}

type p3WASIEndpoint struct {
	Method   string         `json:"method"`
	Path     string         `json:"path"`
	Mode     string         `json:"mode"`
	Response p3WASIResponse `json:"response"`
}

type p3WASIServer struct {
	Name      string           `json:"name"`
	Kind      string           `json:"kind"`
	Endpoints []p3WASIEndpoint `json:"endpoints"`
}

type p3WASIManifest struct {
	Root       string            `json:"root"`
	World      string            `json:"world"`
	Proposals  []string          `json:"proposals"`
	Servers    []p3WASIServer    `json:"servers"`
	Operations []p3WASIOperation `json:"operations"`
}

func TestWASISuiteCommands(t *testing.T) {
	dir := os.Getenv("WAGO_WASITEST_DIR")
	if dir == "" {
		const reason = "set WAGO_WASITEST_DIR to a checked-out WebAssembly/wasi-testsuite to run"
		if runtime.Compiler == "tinygo" {
			t.Log(reason)
		} else {
			t.Skip(reason)
		}
		return
	}
	wasms, _ := filepath.Glob(filepath.Join(dir, "tests", "rust", "testsuite", "wasm32-wasip3", "*.wasm"))
	if len(wasms) == 0 {
		t.Fatalf("no wasm32-wasip3 tests under %s", dir)
	}
	sort.Strings(wasms)

	ctx := context.Background()
	components, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer components.Close()

	var pass, fail, skip int
	for _, wasmPath := range wasms {
		name := strings.TrimSuffix(filepath.Base(wasmPath), ".wasm")
		manifest, err := loadP3WASIManifest(strings.TrimSuffix(wasmPath, ".wasm") + ".json")
		if err != nil {
			t.Fatal(err)
			return
		}
		switch manifest.World {
		case "":
		case "wasi:http/service":
			skip++
			continue
		default:
			t.Errorf("%s: no upstream test runner for world %q", name, manifest.World)
			fail++
			continue
		}
		if !commandOperations(manifest.Operations) {
			skip++
			continue
		}
		t.Run(name, func(t *testing.T) {
			if reason := runOneP3WASITest(ctx, components, wasmPath, manifest); reason != "" {
				fail++
				t.Error(reason)
				return
			}
			pass++
		})
	}
	t.Logf("TOTAL[wasip3-command]: passed=%d failed=%d skipped=%d (of %d)", pass, fail, skip, len(wasms))
	if pass == 0 {
		t.Fatal("no wasi tests passed — the suite did not actually run")
	}
}

func loadP3WASIManifest(path string) (p3WASIManifest, error) {
	var manifest p3WASIManifest
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return manifest, nil
	}
	if err != nil {
		return manifest, err
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, fmt.Errorf("decode WASI manifest %s: %w", path, err)
	}
	return manifest, nil
}

func TestWASIManifestRejectsMalformedOperations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(path, []byte(`{"operations":[`), 0600); err != nil {
		t.Fatal(err)
		return
	}
	if _, err := loadP3WASIManifest(path); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("malformed manifest returned %v, want an error naming the fixture", err)
	}
}

func TestInteractiveWriteFailsWhenGuestExits(t *testing.T) {
	components, err := newTestComponentRuntime(t, context.Background())
	if err != nil {
		t.Fatal(err)
		return
	}
	defer components.Close()
	manifest := p3WASIManifest{Operations: []p3WASIOperation{
		{Type: "run"},
		{Type: "write", ID: "stdin", Payload: "unread input"},
		{Type: "wait"},
	}}
	err = runP3InteractiveTest(components, "testdata/clock-stackful.wasm", manifest)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write after guest exit = %v, want %v", err, io.ErrClosedPipe)
	}
}

func commandOperations(operations []p3WASIOperation) bool {
	for _, operation := range operations {
		if operation.Type != "run" && operation.Type != "wait" {
			return false
		}
	}
	return true
}

func runOneP3WASITest(ctx context.Context, components component.Service, wasmPath string, manifest p3WASIManifest) string {
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		return err.Error()
	}
	operation := p3WASIOperation{Type: "run"}
	wantExit := 0
	for _, candidate := range manifest.Operations {
		switch candidate.Type {
		case "run":
			operation = candidate
		case "wait":
			wantExit = candidate.ExitCode
		}
	}
	env := make([]string, 0, len(operation.Env))
	for key, value := range operation.Env {
		env = append(env, key+"="+value)
	}
	sort.Strings(env)
	cfg := p3.Config{
		Args: append([]string{filepath.Base(wasmPath)}, operation.Args...),
		Env:  env,
		SocketPolicy: func(context.Context, p3.SocketOperation, netip.AddrPort) bool {
			return true
		},
	}
	if manifest.Root != "" {
		hostRoot, err := os.MkdirTemp("", "wago-wasi-p3-")
		if err != nil {
			return "temp root: " + err.Error()
		}
		defer os.RemoveAll(hostRoot)
		if err = copyP3WASITree(filepath.Join(filepath.Dir(wasmPath), manifest.Root), hostRoot); err != nil {
			return "copy root: " + err.Error()
		}
		cfg.Mounts = []p3.Preopen{{GuestPath: "/", HostPath: hostRoot, Read: true, Write: true, MutateDirectory: true}}
	}
	var stdout, stderr bytes.Buffer
	cfg.Stdout, cfg.Stderr = &stdout, &stderr
	testCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	gotExit := 0
	if err := p3.Run(testCtx, components, wasm, cfg); err != nil {
		var exit *p3.ExitError
		if !errors.As(err, &exit) {
			return fmt.Sprintf("trap: %v; stderr: %s", err, strings.TrimSpace(stderr.String()))
		}
		gotExit = int(exit.Code)
	}
	if gotExit != wantExit {
		return fmt.Sprintf("exit code %d, want %d; stderr: %s", gotExit, wantExit, strings.TrimSpace(stderr.String()))
	}
	return ""
}

func TestWASISuiteHTTPServices(t *testing.T) {
	dir := os.Getenv("WAGO_WASITEST_DIR")
	if dir == "" {
		if runtime.Compiler == "tinygo" {
			t.Log("set WAGO_WASITEST_DIR to run upstream HTTP service tests")
		} else {
			t.Skip("set WAGO_WASITEST_DIR to run upstream HTTP service tests")
		}
		return
	}
	wasms, _ := filepath.Glob(filepath.Join(dir, "tests", "rust", "testsuite", "wasm32-wasip3", "*.wasm"))
	sort.Strings(wasms)
	components, err := newTestComponentRuntime(t, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer components.Close()

	var pass, fail int
	for _, wasmPath := range wasms {
		manifest, err := loadP3WASIManifest(strings.TrimSuffix(wasmPath, ".wasm") + ".json")
		if err != nil {
			t.Fatal(err)
			return
		}
		if manifest.World != "wasi:http/service" {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(wasmPath), ".wasm")
		if t.Run(name, func(t *testing.T) {
			if err := runP3HTTPServiceTest(components, wasmPath, manifest); err != nil {
				t.Fatal(err)
			}
		}) {
			pass++
		} else {
			fail++
		}
	}
	if pass+fail == 0 {
		t.Fatal("no wasi HTTP service tests ran")
	}
	t.Logf("TOTAL[wasip3-http-service]: passed=%d failed=%d", pass, fail)
}

func TestWASISuiteInteractive(t *testing.T) {
	dir := os.Getenv("WAGO_WASITEST_DIR")
	if dir == "" {
		if runtime.Compiler == "tinygo" {
			t.Log("set WAGO_WASITEST_DIR to run upstream interactive tests")
		} else {
			t.Skip("set WAGO_WASITEST_DIR to run upstream interactive tests")
		}
		return
	}
	wasms, _ := filepath.Glob(filepath.Join(dir, "tests", "rust", "testsuite", "wasm32-wasip3", "*.wasm"))
	sort.Strings(wasms)
	components, err := newTestComponentRuntime(t, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer components.Close()

	var pass, fail int
	for _, wasmPath := range wasms {
		manifest, err := loadP3WASIManifest(strings.TrimSuffix(wasmPath, ".wasm") + ".json")
		if err != nil {
			t.Fatal(err)
			return
		}
		if manifest.World != "" || commandOperations(manifest.Operations) {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(wasmPath), ".wasm")
		if t.Run(name, func(t *testing.T) {
			if err := runP3InteractiveTest(components, wasmPath, manifest); err != nil {
				t.Fatal(err)
			}
		}) {
			pass++
		} else {
			fail++
		}
	}
	if pass+fail == 0 {
		t.Fatal("no wasi interactive tests ran")
	}
	t.Logf("TOTAL[wasip3-interactive]: passed=%d failed=%d", pass, fail)
}

func runP3InteractiveTest(components component.Service, wasmPath string, manifest p3WASIManifest) error {
	operations := manifest.Operations
	if len(operations) < 2 || operations[0].Type != "run" || operations[len(operations)-1].Type != "wait" {
		return errors.New("interactive test must start with run and end with wait")
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		return err
	}
	stdinReader, stdinWriter := io.Pipe()
	defer stdinReader.Close()
	defer stdinWriter.Close()
	stdout, stderr := newObservedWriter(), newObservedWriter()
	cfg := p3.Config{
		Stdin: stdinReader, Stdout: stdout, Stderr: stderr,
		Args: []string{filepath.Base(wasmPath)},
		SocketPolicy: func(context.Context, p3.SocketOperation, netip.AddrPort) bool {
			return true
		},
	}
	cfg.Args = append(cfg.Args, operations[0].Args...)
	for key, value := range operations[0].Env {
		cfg.Env = append(cfg.Env, key+"="+value)
	}
	sort.Strings(cfg.Env)
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stopStdin := context.AfterFunc(ctx, func() { _ = stdinReader.CloseWithError(ctx.Err()) })
	defer stopStdin()
	go func() {
		err := p3.Run(ctx, components, wasm, cfg)
		_ = stdinReader.CloseWithError(err)
		done <- err
	}()

	var socket io.ReadWriteCloser
	defer func() {
		if socket != nil {
			_ = socket.Close()
		}
	}()
	for i, operation := range operations[1:] {
		switch operation.Type {
		case "write":
			if operation.ID != "stdin" {
				return fmt.Errorf("unsupported write target %q", operation.ID)
			}
			if _, err := io.WriteString(stdinWriter, operation.Payload); err != nil {
				return err
			}
		case "read":
			writer := stdout
			if operation.ID == "stderr" {
				writer = stderr
			} else if operation.ID != "stdout" {
				return fmt.Errorf("unsupported read target %q", operation.ID)
			}
			got, err := writer.take(ctx, len(operation.Payload))
			if err != nil {
				return err
			}
			if got != operation.Payload {
				return fmt.Errorf("%s = %q, want %q", operation.ID, got, operation.Payload)
			}
		case "connect":
			if operation.Protocol != "tcp" || socket != nil {
				return fmt.Errorf("unexpected connect for protocol %q", operation.Protocol)
			}
			line, err := stdout.line(ctx)
			if err != nil {
				return err
			}
			socket, err = dialInteractive(ctx, strings.TrimSpace(line))
			if err != nil {
				return err
			}
		case "send":
			if socket == nil {
				return errors.New("send before connect")
			}
			if _, err := io.WriteString(socket, operation.Payload); err != nil {
				return err
			}
		case "recv":
			if socket == nil {
				return errors.New("recv before connect")
			}
			buf := make([]byte, len(operation.Payload))
			if _, err := io.ReadFull(socket, buf); err != nil {
				return err
			}
			if string(buf) != operation.Payload {
				return fmt.Errorf("socket response %q, want %q", buf, operation.Payload)
			}
		case "wait":
			if i != len(operations)-2 {
				return errors.New("wait must be the final interactive operation")
			}
			_ = stdinWriter.Close()
			select {
			case err := <-done:
				gotExit := 0
				if err != nil {
					var exit *p3.ExitError
					if !errors.As(err, &exit) {
						return fmt.Errorf("run: %w; stderr: %s", err, stderr.String())
					}
					gotExit = int(exit.Code)
				}
				if gotExit != operation.ExitCode {
					return fmt.Errorf("exit code %d, want %d", gotExit, operation.ExitCode)
				}
			case <-ctx.Done():
				return fmt.Errorf("wait: %w; stderr: %s", ctx.Err(), stderr.String())
			}
		default:
			return fmt.Errorf("unsupported operation %q", operation.Type)
		}
	}
	return nil
}

type observedWriter struct {
	mu     sync.Mutex
	data   []byte
	notify chan struct{}
}

func newObservedWriter() *observedWriter { return &observedWriter{notify: make(chan struct{}, 1)} }

func (w *observedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.data = append(w.data, p...)
	w.mu.Unlock()
	select {
	case w.notify <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (w *observedWriter) take(ctx context.Context, count int) (string, error) {
	for {
		w.mu.Lock()
		if len(w.data) >= count {
			value := string(w.data[:count])
			w.data = append(w.data[:0], w.data[count:]...)
			w.mu.Unlock()
			return value, nil
		}
		w.mu.Unlock()
		select {
		case <-w.notify:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func (w *observedWriter) line(ctx context.Context) (string, error) {
	for {
		w.mu.Lock()
		if end := bytes.IndexByte(w.data, '\n'); end >= 0 {
			value := string(w.data[:end+1])
			w.data = append(w.data[:0], w.data[end+1:]...)
			w.mu.Unlock()
			return value, nil
		}
		w.mu.Unlock()
		select {
		case <-w.notify:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func (w *observedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.data)
}

func runP3HTTPServiceTest(components component.Service, wasmPath string, manifest p3WASIManifest) error {
	operations := manifest.Operations
	if len(operations) < 4 || operations[0].Type != "run" || operations[len(operations)-2].Type != "kill" || operations[len(operations)-1].Type != "wait" {
		return errors.New("HTTP service test requires run, one or more requests, kill and wait")
	}
	// The embedded handler has no server process to launch, signal, or wait on.
	requests := operations[1 : len(operations)-2]
	for _, operation := range requests {
		if operation.Type != "request" {
			return fmt.Errorf("unsupported HTTP service operation %q", operation.Type)
		}
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		return err
	}
	env := map[string]string{}
	for key, value := range operations[0].Env {
		env[key] = value
	}
	for _, server := range manifest.Servers {
		env["HTTP_SERVER_"+strings.ToUpper(server.Name)] = server.Name + ".test"
	}
	envList := make([]string, 0, len(env))
	for key, value := range env {
		envList = append(envList, key+"="+value)
	}
	sort.Strings(envList)
	var stderr bytes.Buffer
	cfg := p3.Config{Env: envList, Stderr: &stderr, HTTPTransport: p3WASITransport{servers: manifest.Servers}}
	handler, err := p3.NewHTTPHandler(components, wasm, cfg)
	if err != nil {
		return err
	}
	for _, operation := range requests {
		requestCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		request := httptest.NewRequest(operation.Method, "http://component.test"+operation.Path, strings.NewReader(operation.Body)).WithContext(requestCtx)
		for name, value := range operation.Headers {
			request.Header.Set(name, value)
		}
		response := httptest.NewRecorder()
		if err := serveP3HTTP(handler, response, request); err != nil {
			cancel()
			return err
		}
		cancel()
		got := response.Result()
		body, readErr := io.ReadAll(got.Body)
		_ = got.Body.Close()
		if readErr != nil {
			return readErr
		}
		if got.StatusCode != operation.Response.Status {
			return fmt.Errorf("%s %s: status %d, want %d; stderr: %s", operation.Method, operation.Path, got.StatusCode, operation.Response.Status, strings.TrimSpace(stderr.String()))
		}
		wantBody := operation.Response.Body + strings.Join(operation.Response.Chunks, "")
		if string(body) != wantBody {
			return fmt.Errorf("%s %s: body %q, want %q", operation.Method, operation.Path, body, wantBody)
		}
		for name, want := range operation.Response.Headers {
			if got.Header.Get(name) != want {
				return fmt.Errorf("%s %s: header %s = %q, want %q", operation.Method, operation.Path, name, got.Header.Get(name), want)
			}
		}
		for name, want := range operation.Response.Trailers {
			if got.Trailer.Get(name) != want {
				return fmt.Errorf("%s %s: trailer %s = %q, want %q", operation.Method, operation.Path, name, got.Trailer.Get(name), want)
			}
		}
	}
	return nil
}

func serveP3HTTP(handler http.Handler, response *httptest.ResponseRecorder, request *http.Request) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("HTTP handler panic: %v", recovered)
		}
	}()
	handler.ServeHTTP(response, request)
	return nil
}

type p3WASITransport struct{ servers []p3WASIServer }

func (transport p3WASITransport) RoundTrip(request *http.Request) (*http.Response, error) {
	host := request.URL.Hostname()
	if strings.HasSuffix(host, ".invalid") {
		return nil, wasiip.NewNameResolutionError(host, wasiip.Unresolvable)
	}
	name := strings.TrimSuffix(host, ".test")
	for _, server := range transport.servers {
		if server.Name != name {
			continue
		}
		if server.Kind == "closed" {
			return nil, syscall.ECONNREFUSED
		}
		for _, endpoint := range server.Endpoints {
			if endpoint.Method != request.Method || endpoint.Path != request.URL.RequestURI() {
				continue
			}
			return p3EndpointResponse(request, endpoint)
		}
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: make(http.Header)}, nil
	}
	return nil, wasiip.NewNameResolutionError(host, wasiip.Unresolvable)
}

func p3EndpointResponse(request *http.Request, endpoint p3WASIEndpoint) (*http.Response, error) {
	response := endpoint.Response
	if response.Status == 0 {
		response.Status = http.StatusOK
	}
	body := response.Body + strings.Join(response.Chunks, "")
	headers := make(http.Header)
	for name, value := range response.Headers {
		headers.Set(name, value)
	}
	if endpoint.Mode == "echo-body" || endpoint.Mode == "echo-headers" {
		data, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		if endpoint.Mode == "echo-body" {
			body = string(data)
		}
	}
	if endpoint.Mode == "echo-headers" {
		headers.Set("x-request-method", request.Method)
		headers.Set("x-request-path", request.URL.RequestURI())
		for name, values := range request.Header {
			for _, value := range values {
				headers.Add("x-echo-"+name, value)
			}
		}
		if request.Host != "" {
			headers.Set("x-echo-host", request.Host)
		}
		for _, value := range request.TransferEncoding {
			headers.Add("x-echo-transfer-encoding", value)
		}
		if len(request.TransferEncoding) == 0 && len(request.Trailer) != 0 && request.ContentLength < 0 {
			headers.Set("x-echo-transfer-encoding", "chunked")
		}
		if request.ContentLength >= 0 {
			headers.Set("x-echo-content-length", fmt.Sprint(request.ContentLength))
		}
		for name, values := range request.Trailer {
			for _, value := range values {
				headers.Add("x-trailer-"+name, value)
			}
		}
	}
	trailers := make(http.Header)
	for name, value := range response.Trailers {
		trailers.Set(name, value)
	}
	return &http.Response{
		StatusCode: response.Status,
		Header:     headers,
		Body:       io.NopCloser(strings.NewReader(body)),
		Trailer:    trailers,
	}, nil
}

func copyP3WASITree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		defer input.Close()
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(output, input)
		closeErr := output.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
}
