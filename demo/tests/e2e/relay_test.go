// Package e2e_test runs the demo as separate processes, as it is deployed:
// two servers, a queue worker and commands on one database.
package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"

	"app/bootstrap"
)

// TestMain runs the demo app itself when a test starts the test binary as
// one of the app's processes.
func TestMain(m *testing.M) {
	if args, ok := os.LookupEnv("DEMO_APP_ARGS"); ok {
		os.Args = append([]string{"app"}, strings.Fields(args)...)
		laravel.Run(bootstrap.Options())
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// deployment is the demo's processes, sharing a directory and a database.
type deployment struct {
	t   *testing.T
	dir string
	env []string
}

func deploy(t *testing.T) *deployment {
	t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	d := &deployment{t: t, dir: t.TempDir()}
	d.env = append(os.Environ(),
		"APP_ENV=local",
		"APP_DEBUG=false",
		"APP_KEY=base64:"+base64.StdEncoding.EncodeToString(key),
		"DATABASE_URL=sqlite:database.sqlite",
		"SESSION_DRIVER=database",
		"CACHE_STORE=database",
		"QUEUE_CONNECTION=database",
		"LOG_CHANNEL=stderr",
		"LOG_LEVEL=warning",
	)
	return d
}

func (d *deployment) command(args string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Dir = d.dir
	cmd.Env = append(d.env, "DEMO_APP_ARGS="+args)
	return cmd
}

// run runs a command of the app to its end.
func (d *deployment) run(args string) string {
	d.t.Helper()
	out, err := d.command(args).CombinedOutput()
	if err != nil {
		d.t.Fatalf("app %s: %v\n%s", args, err, out)
	}
	return string(out)
}

// start starts a long-running process of the app, which the test stops when
// it ends.
func (d *deployment) start(args string) {
	d.t.Helper()
	cmd := d.command(args)
	var out syncBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
		if d.t.Failed() {
			d.t.Logf("app %s:\n%s", args, out.String())
		}
	})
}

// serve starts a server and returns its address once it answers.
func (d *deployment) serve() string {
	d.t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		d.t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	d.start(fmt.Sprintf("serve --host 127.0.0.1 --port %d", port))
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	for deadline := time.Now().Add(30 * time.Second); ; {
		if resp, err := http.Get(base + "/up"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return base
			}
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("the server on %s didn't start", base)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// browser is a signed-in browser on one server.
type browser struct {
	t    *testing.T
	base string
	http *http.Client
}

var tokenField = regexp.MustCompile(`name="_token" value="([^"]+)"`)

// signIn signs the seeded admin in on the server at base.
func signIn(t *testing.T, base string) *browser {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	b := &browser{t: t, base: base, http: &http.Client{Jar: jar}}
	page := b.get("/admin/login")
	token := tokenField.FindStringSubmatch(page)
	if token == nil {
		t.Fatalf("no CSRF token on the sign-in page:\n%s", page)
	}
	resp, err := b.http.PostForm(base+"/admin/login", url.Values{
		"_token": {token[1]}, "email": {"test@example.com"}, "password": {"password"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Request.URL.Path != "/admin" && resp.Request.URL.Path != "/admin/" {
		t.Fatalf("signing in ended on %s (%s)", resp.Request.URL, resp.Status)
	}
	return b
}

func (b *browser) get(path string) string {
	b.t.Helper()
	resp, err := b.http.Get(b.base + path)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		b.t.Fatalf("GET %s: %s\n%s", path, resp.Status, body)
	}
	return string(body)
}

// act posts values to one of page's actions, as htmx does.
func (b *browser) act(page, action string, values url.Values) {
	b.t.Helper()
	loaded, err := b.http.Get(b.base + page)
	if err != nil {
		b.t.Fatal(err)
	}
	loaded.Body.Close()
	req, _ := http.NewRequest(http.MethodPost, b.base+action, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", b.base+page)
	req.Header.Set("X-CSRF-Token", loaded.Header.Get("X-CSRF-Token"))
	resp, err := b.http.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b.t.Fatalf("POST %s: %s\n%s", action, resp.Status, body)
	}
}

// stream opens the panel's event stream, as an open admin page does, and
// returns its lines.
func (b *browser) stream() <-chan string {
	b.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	b.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, b.base+"/admin/ir/sse", nil)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := b.http.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		b.t.Fatalf("the event stream: %s", resp.Status)
	}
	lines := make(chan string, 256)
	go func() {
		defer resp.Body.Close()
		defer close(lines)
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	return lines
}

// await waits for a line of the stream that holds each of want, skipping the
// rest.
func await(t *testing.T, lines <-chan string, what string, want ...string) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("the stream ended before %s reached it", what)
			}
			matched := true
			for _, w := range want {
				matched = matched && strings.Contains(line, w)
			}
			if matched {
				return
			}
		case <-timeout:
			t.Fatalf("%s didn't reach the other server's stream: no line with %q", what, want)
		}
	}
}

// Two servers, a queue worker and a command share a database. A post changed
// in any of them refreshes the posts table open on the first server, as
// RelayDatabase carries the refresh there.
func TestChangesReachEveryServersBrowsers(t *testing.T) {
	if testing.Short() {
		t.Skip("starts the demo's processes")
	}
	d := deploy(t)
	d.run("migrate --seed")
	first, second := d.serve(), d.serve()
	d.start("queue:work")

	watching := signIn(t, first).stream()
	editor := signIn(t, second)

	// Another server's Iridium action deletes the post with ID 3.
	editor.act("/admin/post", "/admin/post/table/bulk-actions/delete", url.Values{"ids": {"3"}})
	await(t, watching, "a post deleted on the other server", `sync-posts`)

	// A queue job: the draft with ID 2.
	if out := d.run("posts:publish 2"); !strings.Contains(out, "Queued") {
		t.Fatalf("posts:publish: %s", out)
	}
	await(t, watching, "a post published by the queue worker", `sync-posts`)

	// A one-off command, which runs no ticks: the draft with ID 4. Its edit
	// form hears of the change too.
	d.run("posts:publish --now 4")
	await(t, watching, "a post published by a command", `record-changed-post`, `"recordId":"4"`)
}

// syncBuffer is a bytes.Buffer that a process's output and the test share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
