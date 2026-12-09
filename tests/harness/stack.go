// Package harness starts a private copy of the whole system for tests: its own
// PostgreSQL cluster, Redis, engine and API processes, on free ports and in a
// temporary directory. Nothing is mocked.
//
// It needs the engine and API binaries (MP_ENGINE_BIN, MP_API_BIN), PostgreSQL
// server binaries and redis-server. Tests are skipped, with a message, when
// MP_ENGINE_BIN is not set.
package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	pb "matchpoint/gen/enginev1"
)

// Stack is a running system.
type Stack struct {
	Dir        string
	EngineData string
	APIURL     string
	Token      string
	DBURL      string
	AdminEmail string
	AdminPass  string

	pgBin      string
	pgPort     int
	redisPort  int
	enginePort int
	apiPort    int
	metrics    int

	mu    sync.Mutex
	procs map[string]*exec.Cmd
	// EngineEnv is added to the engine's environment at its next start.
	EngineEnv []string
	// APIEnv is added to the API's environment at its next start.
	APIEnv []string
}

func secret() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func postgresBin() string {
	if dir := os.Getenv("MP_PG_BIN"); dir != "" {
		return dir
	}
	found, _ := filepath.Glob("/usr/lib/postgresql/*/bin")
	sort.Strings(found)
	if len(found) == 0 {
		return ""
	}
	return found[len(found)-1]
}

// Start brings up a new, empty system. Close it with Stop.
func Start() (*Stack, error) {
	if os.Getenv("MP_ENGINE_BIN") == "" || os.Getenv("MP_API_BIN") == "" {
		return nil, ErrNotConfigured
	}
	// Not /tmp: it is often a RAM disk, where fdatasync costs nothing and the
	// durability being tested would not be real.
	base := os.Getenv("MP_TEST_TMP")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		base = filepath.Join(home, ".cache", "mp-test")
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(base, "stack-")
	if err != nil {
		return nil, err
	}
	s := &Stack{
		Dir: dir, EngineData: filepath.Join(dir, "engine"), Token: secret(), pgBin: postgresBin(),
		AdminEmail: "admin@test.matchpoint.test", AdminPass: "admin-" + secret(),
		pgPort: freePort(), redisPort: freePort(), enginePort: freePort(), apiPort: freePort(), metrics: freePort(),
		procs: map[string]*exec.Cmd{},
	}
	s.APIURL = fmt.Sprintf("http://127.0.0.1:%d", s.apiPort)
	password := secret()
	s.DBURL = fmt.Sprintf("postgres://matchpoint:%s@127.0.0.1:%d/postgres?sslmode=disable", password, s.pgPort)

	pwfile := filepath.Join(dir, "pw")
	if err := os.WriteFile(pwfile, []byte(password), 0o600); err != nil {
		return nil, err
	}
	out, err := exec.Command(filepath.Join(s.pgBin, "initdb"), "-D", filepath.Join(dir, "pg"), "-U", "matchpoint",
		"--auth=scram-sha-256", "--pwfile="+pwfile, "-E", "UTF8").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("initdb: %v: %s", err, out)
	}
	for _, step := range []func() error{s.StartPostgres, s.StartRedis, s.StartEngine, s.StartAPI} {
		if err := step(); err != nil {
			s.Stop()
			return nil, err
		}
	}
	return s, nil
}

// ErrNotConfigured means the binaries were not provided.
var ErrNotConfigured = fmt.Errorf("set MP_ENGINE_BIN and MP_API_BIN to run the system tests")

// Run is for TestMain: it owns one stack for a package's tests.
func Run(m *testing.M, target **Stack) {
	stack, err := Start()
	if err == ErrNotConfigured {
		fmt.Println("SKIPPED:", err)
		os.Exit(0)
	}
	if err != nil {
		fmt.Println("could not start the test stack:", err)
		os.Exit(1)
	}
	*target = stack
	code := m.Run()
	if code != 0 {
		for _, name := range []string{"engine", "api"} {
			fmt.Printf("---- last lines of %s.log\n%s\n", name, stack.Logs(name, 30))
		}
	}
	stack.Stop()
	os.Exit(code)
}

// Logs returns the end of a component's log.
func (s *Stack) Logs(name string, lines int) string {
	data, _ := os.ReadFile(filepath.Join(s.Dir, name+".log"))
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n")
}

func (s *Stack) spawn(name string, env []string, binary string, args ...string) error {
	log, err := os.OpenFile(filepath.Join(s.Dir, name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return err
	}
	s.mu.Lock()
	s.procs[name] = cmd
	s.mu.Unlock()
	return nil
}

func (s *Stack) signal(name string, sig syscall.Signal) {
	s.mu.Lock()
	cmd := s.procs[name]
	delete(s.procs, name)
	s.mu.Unlock()
	if cmd == nil {
		return
	}
	_ = cmd.Process.Signal(sig)
	done := make(chan struct{})
	go func() { _, _ = cmd.Process.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

// WaitExit waits for a process to exit by itself and returns its exit code.
func (s *Stack) WaitExit(name string, timeout time.Duration) (int, error) {
	s.mu.Lock()
	cmd := s.procs[name]
	s.mu.Unlock()
	if cmd == nil {
		return 0, fmt.Errorf("%s is not running", name)
	}
	type result struct {
		state *os.ProcessState
		err   error
	}
	done := make(chan result, 1)
	go func() { state, err := cmd.Process.Wait(); done <- result{state, err} }()
	select {
	case r := <-done:
		s.mu.Lock()
		delete(s.procs, name)
		s.mu.Unlock()
		if r.err != nil {
			return 0, r.err
		}
		return r.state.ExitCode(), nil
	case <-time.After(timeout):
		return 0, fmt.Errorf("%s did not exit", name)
	}
}

func waitFor(what string, timeout time.Duration, ready func() error) error {
	deadline := time.Now().Add(timeout)
	for {
		err := ready()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: %w", what, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func dialable(port int) func() error {
	return func() error {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err != nil {
			return err
		}
		return conn.Close()
	}
}

// StartPostgres starts the private cluster.
func (s *Stack) StartPostgres() error {
	out := filepath.Join(s.Dir, "postgres.log")
	options := fmt.Sprintf("-p %d -c listen_addresses=127.0.0.1 -c unix_socket_directories=%s", s.pgPort, s.Dir)
	cmd := exec.Command(filepath.Join(s.pgBin, "pg_ctl"), "-D", filepath.Join(s.Dir, "pg"), "-l", out, "-w", "-o", options, "start")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pg_ctl start: %v: %s", err, s.Logs("postgres", 10))
	}
	return nil
}

// StopPostgres stops it, dropping connections.
func (s *Stack) StopPostgres() error {
	return exec.Command(filepath.Join(s.pgBin, "pg_ctl"), "-D", filepath.Join(s.Dir, "pg"), "-m", "immediate", "-w", "stop").Run()
}

// StartRedis starts Redis.
func (s *Stack) StartRedis() error {
	if err := s.spawn("redis", nil, "redis-server", "--port", fmt.Sprint(s.redisPort), "--bind", "127.0.0.1",
		"--dir", s.Dir, "--save", "", "--appendonly", "no"); err != nil {
		return err
	}
	return waitFor("redis", 10*time.Second, dialable(s.redisPort))
}

// KillRedis stops Redis abruptly.
func (s *Stack) KillRedis() { s.signal("redis", syscall.SIGKILL) }

func (s *Stack) engineEnv() []string {
	return append([]string{
		fmt.Sprintf("MP_ENGINE_ADDR=127.0.0.1:%d", s.enginePort), "MP_ENGINE_DATA_DIR=" + s.EngineData,
		"MP_ENGINE_TOKEN=" + s.Token, "MP_ENGINE_SNAPSHOT_EVERY=200",
	}, s.EngineEnv...)
}

// SpawnEngine starts the engine without waiting for it to be ready.
func (s *Stack) SpawnEngine() error {
	if err := s.spawn("engine", s.engineEnv(), os.Getenv("MP_ENGINE_BIN")); err != nil {
		return err
	}
	return waitFor("engine port", 20*time.Second, dialable(s.enginePort))
}

// StartEngine starts the engine and waits for successful recovery.
func (s *Stack) StartEngine() error {
	if err := s.SpawnEngine(); err != nil {
		return err
	}
	return waitFor("engine", 30*time.Second, func() error {
		status, err := s.EngineStatus()
		if err != nil {
			return err
		}
		if status.GetState() != pb.EngineStatus_STATE_READY {
			return fmt.Errorf("state %v: %s", status.GetState(), status.GetFailure())
		}
		return nil
	})
}

// StopEngine asks the engine to exit cleanly.
func (s *Stack) StopEngine() { s.signal("engine", syscall.SIGTERM) }

// KillEngine is a crash.
func (s *Stack) KillEngine() { s.signal("engine", syscall.SIGKILL) }

// StartAPI starts the API and waits until it is ready.
func (s *Stack) StartAPI() error {
	env := append([]string{
		fmt.Sprintf("API_ADDR=127.0.0.1:%d", s.apiPort), fmt.Sprintf("API_METRICS_ADDR=127.0.0.1:%d", s.metrics),
		"DATABASE_URL=" + s.DBURL, fmt.Sprintf("REDIS_URL=redis://127.0.0.1:%d/0", s.redisPort),
		fmt.Sprintf("ENGINE_ADDR=127.0.0.1:%d", s.enginePort), "ENGINE_TOKEN=" + s.Token,
		"ADMIN_EMAIL=" + s.AdminEmail, "ADMIN_PASSWORD=" + s.AdminPass,
		"RATE_LIMIT_AUTH_PER_MINUTE=100000", "RATE_LIMIT_ORDERS_PER_MINUTE=1000000", "RATE_LIMIT_API_PER_MINUTE=1000000",
	}, s.APIEnv...)
	if err := s.spawn("api", env, os.Getenv("MP_API_BIN")); err != nil {
		return err
	}
	return waitFor("api", 30*time.Second, func() error {
		response, err := http.Get(s.APIURL + "/healthz")
		if err != nil {
			return err
		}
		return response.Body.Close()
	})
}

// StopAPI stops the API cleanly.
func (s *Stack) StopAPI() { s.signal("api", syscall.SIGTERM) }

// KillAPI is a crash.
func (s *Stack) KillAPI() { s.signal("api", syscall.SIGKILL) }

// MetricsURL is the Prometheus endpoint.
func (s *Stack) MetricsURL() string { return fmt.Sprintf("http://127.0.0.1:%d/metrics", s.metrics) }

// Stop ends every process and deletes the temporary directory.
func (s *Stack) Stop() {
	s.signal("api", syscall.SIGKILL)
	s.signal("engine", syscall.SIGKILL)
	s.signal("redis", syscall.SIGKILL)
	_ = s.StopPostgres()
	_ = os.RemoveAll(s.Dir)
}

// Engine opens a direct gRPC client to the engine.
func (s *Stack) Engine() (pb.MatchingEngineClient, context.Context, func(), error) {
	conn, err := grpc.NewClient(fmt.Sprintf("127.0.0.1:%d", s.enginePort), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	ctx = metadata.AppendToOutgoingContext(ctx, "x-engine-token", s.Token)
	return pb.NewMatchingEngineClient(conn), ctx, func() { cancel(); _ = conn.Close() }, nil
}

// EngineStatus asks the engine directly.
func (s *Stack) EngineStatus() (*pb.EngineStatus, error) {
	client, ctx, done, err := s.Engine()
	if err != nil {
		return nil, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return client.GetEngineStatus(ctx, &pb.EngineStatusRequest{})
}

// Response is a decoded HTTP answer.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// JSON decodes the body into v.
func (r Response) JSON(v any) error { return json.Unmarshal(r.Body, v) }

// Code returns the API error code, or "".
func (r Response) Code() string {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(r.Body, &body)
	return body.Error.Code
}

// Request is one HTTP call. Body may be a value to encode or raw bytes.
type Request struct {
	Method, Path, Token, Key string
	Body                     any
	Headers                  map[string]string
}

var client = &http.Client{Timeout: 20 * time.Second}

// Do sends a request to the API.
func (s *Stack) Do(r Request) (Response, error) {
	var body io.Reader
	switch v := r.Body.(type) {
	case nil:
	case []byte:
		body = bytes.NewReader(v)
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return Response{}, err
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequest(r.Method, s.APIURL+r.Path, body)
	if err != nil {
		return Response{}, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if r.Token != "" {
		request.Header.Set("Authorization", "Bearer "+r.Token)
	}
	if r.Key != "" {
		request.Header.Set("Idempotency-Key", r.Key)
	}
	for k, v := range r.Headers {
		request.Header.Set(k, v)
	}
	response, err := client.Do(request)
	if err != nil {
		return Response{}, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	return Response{Status: response.StatusCode, Header: response.Header, Body: data}, err
}
