package lane

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/michielvha/auth-refresh/internal/config"
)

// requireBrowser skips without the pinned driver, unless AUTH_REFRESH_E2E=1
// (CI) makes a missing browser a failure instead of a silent skip.
func requireBrowser(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("starts a real headless browser")
	}
	if _, err := CheckDriver(); err != nil {
		if os.Getenv("AUTH_REFRESH_E2E") == "1" {
			t.Fatalf("AUTH_REFRESH_E2E=1 but %v", err)
		}
		t.Skipf("%v (AUTH_REFRESH_E2E=1 turns this skip into a failure)", err)
	}
}

// fakeIdP serves the pages a real login passes through, each with a "probe"
// input whose typed value only survives if nothing reloads the page, plus an
// Okta-shaped users/me that answers only when the session cookie is set. It
// counts hits per path, so a test can prove nothing was (re)requested.
type fakeIdP struct {
	*httptest.Server
	mu   sync.Mutex
	hits map[string]int
}

func (f *fakeIdP) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[path]
}

const probeInput = `<input name="probe">`

var idpPages = map[string]string{
	"/login":           `<form><input name="identifier"><input type="password" name="pw"><input type="submit"></form>`,
	"/password":        `<h2>Verify with your password</h2><input type="password" name="credentials.passcode"><input type="submit" value="Verify">`,
	"/device":          `<h1>Enter code</h1><p>Enter the code displayed on your app or device.</p><input name="otc"><input type="submit" id="idSIButton9" value="Next">`,
	"/confirm":         `<h1>Are you trying to sign in to Microsoft Azure CLI?</h1><input type="submit" id="idSIButton9" value="Continue" onclick="location.href='/appverify'">`,
	"/confirm-approve": `<h1>Approve sign-in on another device</h1><input type="submit" value="Approve" onclick="location.href='/appverify'"><input type="button" value="This wasn't me" onclick="location.href='/rejected'">`,
	"/appverify":       `<p>You have signed in to the Microsoft Azure Cross-platform Command Line Interface application</p>`,
	"/rejected":        `<p>Sign-in rejected</p>`,
	"/challenge":       `<p>Push notification sent. On your phone, tap 42 in Okta Verify.</p>`,
	// Reading the body text throws, as a hostile or broken page can.
	"/unreadable": `<p>secret</p><script>Object.defineProperty(document.body,'innerText',{get(){throw new Error('no text for you')}})</script>`,
	// The button starts a 5s busy loop shortly after the click returns.
	"/busy":                `<button id="go" onclick="setTimeout(()=>{const e=Date.now()+5000;while(Date.now()<e){}},300)">go</button>`,
	"/short-text":          `<p>short body</p>`,
	"/long-text":           `<p>` + strings.Repeat("a", 3500) + `</p>`,
	"/long-html":           `<div id="short"><span>ok</span></div><div id="long">` + strings.Repeat("<span>x</span>", 500) + `</div>`,
	"/controls-short-pass": `<button id="ok">OK</button><input id="pw" type="password" name="pw">`,
	"/controls-long":       `<button id="ok">OK</button><button id="longbtn">` + strings.Repeat("L", 95) + `</button>`,
	"/ambiguous":           `<div id="clicked">none</div><button class="save" onclick="document.getElementById('clicked').textContent='save'">Save</button><button class="save" onclick="document.getElementById('clicked').textContent='save-continue'">Save and continue</button><input class="dup-in" name="a"><input class="dup-in" name="b"><input class="dup-pw" id="pw1" type="password" name="pw1"><input class="dup-pw" id="pw2" type="password" name="pw2"><select class="dup-sel" name="s1"><option value="1">One</option></select><select class="dup-sel" name="s2"><option value="2">Two</option></select><div class="dup-html">first-html</div><div class="dup-html">second-html</div><button class="many">M1</button><button class="many">M2</button><button class="many">M3</button><button class="many">M4</button><button class="many">M5</button><button class="many">M6</button><button class="many">M7</button>`,
	"/upload":              `<input id="direct" type="file" multiple onchange="document.getElementById('names').textContent=Array.from(this.files).map(f=>f.name).join(',')"><input id="hidden" type="file" style="display:none" onchange="document.getElementById('names').textContent='chooser:'+Array.from(this.files).map(f=>f.name).join(',')"><button id="pick" onclick="window.__clicks=(window.__clicks||0)+1;document.getElementById('clicks').textContent=String(window.__clicks);document.getElementById('hidden').click()">Pick</button><div id="clicks">0</div><div id="names"></div>`,
	"/typelines":           `<textarea id="body"></textarea><div id="mirror"></div><script>document.getElementById('body').addEventListener('input', e => { document.getElementById('mirror').textContent = JSON.stringify(e.target.value); });</script>`,
	"/download-page":       `<a id="dl" href="/download">Download key</a>`,
}

func newFakeIdP() *fakeIdP {
	f := &fakeIdP{hits: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits[r.URL.Path]++
		f.mu.Unlock()
		switch r.URL.Path {
		case "/bounce":
			_, _ = fmt.Fprint(w, `<html><body>wait<script>setTimeout(()=>location.href="/challenge",30)</script></body></html>`)
		case "/signin":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "ok", Path: "/", Expires: time.Now().Add(time.Hour)})
			_, _ = fmt.Fprint(w, `<html><body>signed in</body></html>`)
		case "/download":
			w.Header().Set("Content-Type", "application/x-pem-file")
			w.Header().Set("Content-Disposition", `attachment; filename="app-key.pem"`)
			_, _ = fmt.Fprint(w, "-----BEGIN PRIVATE KEY-----\nSECRET-KEY-BODY\n-----END PRIVATE KEY-----\n")
		case "/api/v1/users/me":
			w.Header().Set("Content-Type", "application/json")
			if c, err := r.Cookie("sid"); err == nil && c.Value == "ok" {
				_, _ = fmt.Fprint(w, `{"profile":{"login":"alice@example.com"},"lastLogin":"2026-10-22T00:00:00.000Z"}`)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"errorCode":"E0000005","errorSummary":"Invalid session"}`)
		default:
			body, ok := idpPages[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprintf(w, `<html><body>%s%s</body></html>`, probeInput, body)
		}
	})
	f.Server = httptest.NewServer(mux)
	return f
}

func startServe(t *testing.T, cfg *config.Config, state string) (context.CancelFunc, chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() { done <- Serve(ctx, cfg, "work", state, log) }()
	c := &Client{Cfg: cfg, StateDir: state}
	for range 300 {
		if _, err := c.Ping(context.Background(), "work"); err == nil {
			return cancel, done
		}
		select {
		case err := <-done:
			cancel()
			t.Fatalf("serve exited early: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}
	cancel()
	t.Fatal("driver never answered ping")
	return nil, nil
}

func workRow(t *testing.T, rows []LaneStatus) LaneStatus {
	t.Helper()
	for _, r := range rows {
		if r.Lane == "work" {
			return r
		}
	}
	t.Fatalf("no work lane in %+v", rows)
	return LaneStatus{}
}

func TestLaneEndToEnd(t *testing.T) {
	requireBrowser(t)
	idp := newFakeIdP()
	defer idp.Close()

	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	credsFile := filepath.Join(dir, "creds")
	if err := os.WriteFile(credsFile, []byte("[work]\nuser=alice@example.com\npass=hunter2\n[other]\nuser=bob\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(fmt.Appendf(nil, `{"creds_file":%q,"idp":{"org_url":%q},
		"lanes":{"work":{"account":"alice@example.com"},"other":{"account":"bob@example.com"}}}`, credsFile, idp.URL), "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := &Client{Cfg: cfg, StateDir: state}
	send := func(cmd Command) Result {
		t.Helper()
		r, err := c.Send(ctx, "work", cmd)
		if err != nil {
			t.Fatalf("%s: %v", cmd.Action, err)
		}
		return r
	}

	cancel, done := startServe(t, cfg, state)

	if st, err := os.Stat(PathsFor(state, "work").Socket); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("socket must be 0600: %v %v", st, err)
	}

	t.Run("fillcred fills its own lane and never echoes the password", func(t *testing.T) {
		send(Command{Action: "goto", URL: idp.URL + "/login"})
		if r := send(Command{Action: "fillcred", Selector: "input[name=identifier]", Field: "user"}); !r.OK {
			t.Fatalf("fillcred user: %+v", r)
		}
		if r := send(Command{Action: "fillcred", Selector: "input[type=password]", Field: "pass"}); !r.OK {
			t.Fatalf("fillcred pass: %+v", r)
		}
		r := send(Command{Action: "controls"})
		got := fmt.Sprint(r.Extra["controls"])
		if !strings.Contains(got, "alice@example.com") || !strings.Contains(got, "(filled)") || strings.Contains(got, "hunter2") {
			t.Fatalf("controls: %s", got)
		}
	})

	t.Run("cross-lane credentials are refused", func(t *testing.T) {
		r := send(Command{Action: "fillcred", Selector: "input", Field: "user", Section: "other"})
		if r.OK || !strings.Contains(r.Error, "LANE MISMATCH") {
			t.Fatalf("got %+v", r)
		}
	})

	t.Run("out files cannot escape the lane", func(t *testing.T) {
		if r := send(Command{Action: "textfull", File: "../../escape.txt"}); r.OK {
			t.Fatalf("path traversal allowed: %+v", r)
		}
	})

	t.Run("removed actions are gone", func(t *testing.T) {
		for _, a := range []string{"netdump", "labels"} {
			if r := send(Command{Action: a}); r.OK || !strings.Contains(r.Error, "unknown action") {
				t.Errorf("%s: %+v", a, r)
			}
		}
	})

	t.Run("upload, typelines, and download actions work safely", func(t *testing.T) {
		f1 := filepath.Join(dir, "attach1.txt")
		f2 := filepath.Join(dir, "attach2.txt")
		if err := os.WriteFile(f1, []byte("SECRET-UPLOAD-ONE"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f2, []byte("SECRET-UPLOAD-TWO"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Direct single and multi-file upload
		send(Command{Action: "goto", URL: idp.URL + "/upload"})
		r := send(Command{Action: "upload", Selector: "#direct", Files: []string{f1}})
		if !r.OK || r.Extra["files"] != float64(1) || strings.Contains(fmt.Sprint(r.Extra), "SECRET-UPLOAD") {
			t.Fatalf("direct single upload: %+v", r)
		}
		if txt := send(Command{Action: "text"}); !strings.Contains(txt.String(), "attach1.txt") {
			t.Fatalf("page did not observe attach1.txt: %+v", txt)
		}

		r = send(Command{Action: "upload", Selector: "#direct", Files: []string{f1, f2}})
		if !r.OK || r.Extra["files"] != float64(2) || strings.Contains(fmt.Sprint(r.Extra), "SECRET-UPLOAD") {
			t.Fatalf("direct multi upload: %+v", r)
		}
		if txt := send(Command{Action: "text"}); !strings.Contains(txt.String(), "attach1.txt,attach2.txt") {
			t.Fatalf("page did not observe multi upload: %+v", txt)
		}

		// Invalid path under chooser:true fails without clicking
		r = send(Command{Action: "upload", Selector: "#pick", Chooser: true, Files: []string{"relative.txt"}})
		if r.OK {
			t.Fatalf("relative upload must fail: %+v", r)
		}
		if clicks := send(Command{Action: "html", Selector: "#clicks"}); clicks.Extra["html"] != "0" {
			t.Fatalf("chooser click counter = %v, want 0 after bad path", clicks.Extra["html"])
		}

		// Valid chooser:true upload on hidden input
		r = send(Command{Action: "upload", Selector: "#pick", Chooser: true, Files: []string{f1}})
		if !r.OK || r.Extra["files"] != float64(1) {
			t.Fatalf("chooser upload: %+v", r)
		}
		if txt := send(Command{Action: "text"}); !strings.Contains(txt.String(), "chooser:attach1.txt") {
			t.Fatalf("page did not observe chooser upload: %+v", txt)
		}

		// typelines with blank line and empty rejection
		send(Command{Action: "goto", URL: idp.URL + "/typelines"})
		if r := send(Command{Action: "typelines"}); r.OK {
			t.Fatalf("empty typelines must fail: %+v", r)
		}
		if r := send(Command{Action: "click", Selector: "#body"}); !r.OK {
			t.Fatalf("focus textarea: %+v", r)
		}
		r = send(Command{Action: "typelines", Lines: []string{"first", "", "third"}})
		if !r.OK || r.Extra["lines"] != float64(3) || strings.Contains(fmt.Sprint(r.Extra), "first") || strings.Contains(fmt.Sprint(r.Extra), "third") {
			t.Fatalf("typelines: %+v", r)
		}
		if m := send(Command{Action: "html", Selector: "#mirror"}); m.Extra["html"] != `"first\n\nthird"` {
			t.Fatalf("textarea mirror = %v, want %q", m.Extra["html"], `"first\n\nthird"`)
		}

		// download with traversal refusal (zero hits) and valid 0600 save without content leak
		send(Command{Action: "goto", URL: idp.URL + "/download-page"})
		beforeDL := idp.count("/download")
		if r := send(Command{Action: "download", Selector: "#dl", File: "../../escape.pem"}); r.OK {
			t.Fatalf("path traversal download must fail: %+v", r)
		}
		if got := idp.count("/download"); got != beforeDL {
			t.Fatalf("/download hits = %d, want %d after traversal refusal", got, beforeDL)
		}
		r = send(Command{Action: "download", Selector: "#dl"})
		if !r.OK {
			t.Fatalf("download: %+v", r)
		}
		if strings.Contains(fmt.Sprint(r.Extra), "SECRET-KEY-BODY") {
			t.Fatalf("download reply leaked secret contents: %+v", r)
		}
		wantPath := filepath.Join(PathsFor(state, "work").Out, "app-key.pem")
		if r.Extra["filename"] != "app-key.pem" || r.Extra["saved"] != "app-key.pem" || r.Extra["path"] != wantPath {
			t.Fatalf("download metadata: %+v", r)
		}
		st, err := os.Stat(wantPath)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("download file mode: %v %v", st, err)
		}
		body, err := os.ReadFile(wantPath)
		if err != nil || !strings.Contains(string(body), "SECRET-KEY-BODY") || r.Extra["bytes"] != float64(len(body)) {
			t.Fatalf("download file content/bytes: %q %v %+v", body, err, r)
		}
	})

	t.Run("text survives a client-side redirect", func(t *testing.T) {
		for range 5 {
			send(Command{Action: "goto", URL: idp.URL + "/bounce"})
			send(Command{Action: "wait", MS: 30})
			if r := send(Command{Action: "textfull", File: "bounce.txt"}); !r.OK {
				t.Fatalf("textfull across a redirect: %+v", r)
			}
		}
	})

	t.Run("mfa finds the number", func(t *testing.T) {
		send(Command{Action: "goto", URL: idp.URL + "/challenge"})
		n, err := c.MFA(ctx, "work", 3, 100*time.Millisecond)
		if err != nil || n != "42" {
			t.Fatalf("mfa: %q %v", n, err)
		}
		hist, _ := os.ReadFile(filepath.Join(state, "mfa-number.txt"))
		if !strings.Contains(string(hist), "lane=work tap 42") {
			t.Fatalf("history: %q", hist)
		}
	})

	// Every page a login passes through, not just a recognised MFA screen:
	// status and whoami must leave each exactly as it was.
	for _, tc := range []struct {
		path      string
		challenge bool
		readErr   bool
	}{
		{"/login", false, false},
		{"/password", false, false},
		{"/device", false, false},
		{"/confirm", false, false},
		{"/confirm-approve", false, false},
		{"/challenge", true, false},
		{"/unreadable", false, true},
		{"/busy", false, true},
	} {
		t.Run("status and whoami leave "+tc.path+" untouched", func(t *testing.T) {
			url := idp.URL + tc.path
			send(Command{Action: "goto", URL: url})
			marker := "typed-on-" + strings.TrimPrefix(tc.path, "/")
			if r := send(Command{Action: "fill", Selector: "input[name=probe]", Text: marker}); !r.OK {
				t.Fatalf("fill: %+v", r)
			}
			if tc.path == "/busy" {
				send(Command{Action: "click", Selector: "#go"})
				time.Sleep(700 * time.Millisecond)
			}
			pageHits, meHits := idp.count(tc.path), idp.count("/api/v1/users/me")

			start := time.Now()
			row := workRow(t, c.Status(ctx))
			if took := time.Since(start); took > peekBudget+3*time.Second {
				t.Fatalf("status took %s", took)
			}
			if row.PID == 0 || row.Page != url || row.Challenge != tc.challenge || (row.PageError != "") != tc.readErr {
				t.Fatalf("status row: %+v", row)
			}
			if _, err := c.Whoami(ctx, "work"); err == nil || !strings.Contains(err.Error(), "REFUSED") {
				t.Fatalf("whoami on %s must be refused, got %v", tc.path, err)
			}

			r := send(Command{Action: "controls"}) // waits out the busy loop
			if r.URL != url || !strings.Contains(fmt.Sprint(r.Extra["controls"]), marker) {
				t.Fatalf("page changed: url %q controls %v", r.URL, r.Extra["controls"])
			}
			if idp.count(tc.path) != pageHits || idp.count("/api/v1/users/me") != meHits {
				t.Fatalf("status or whoami made requests: page %d->%d, users/me %d->%d",
					pageHits, idp.count(tc.path), meHits, idp.count("/api/v1/users/me"))
			}
		})
	}

	t.Run("ambiguous selector and clicktext actions fail closed unless disambiguated", func(t *testing.T) {
		intPtr := func(v int) *int { return &v }
		boolPtr := func(v bool) *bool { return &v }

		send(Command{Action: "goto", URL: idp.URL + "/ambiguous"})

		// All five selector actions refuse ambiguity without index.
		if r := send(Command{Action: "click", Selector: ".save"}); r.OK || r.Extra["matches"] != float64(2) {
			t.Fatalf("ambiguous click must fail with matches=2: %+v", r)
		}
		if c := send(Command{Action: "html", Selector: "#clicked"}); c.Extra["html"] != "none" {
			t.Fatalf("ambiguous click mutated page: %+v", c)
		}
		if r := send(Command{Action: "fill", Selector: ".dup-in", Text: "x"}); r.OK || r.Extra["matches"] != float64(2) {
			t.Fatalf("ambiguous fill must fail with matches=2: %+v", r)
		}
		if r := send(Command{Action: "fillcred", Selector: ".dup-in", Field: "user"}); r.OK || r.Extra["matches"] != float64(2) {
			t.Fatalf("ambiguous valid-lane fillcred must fail with matches=2: %+v", r)
		}
		if r := send(Command{Action: "select", Selector: ".dup-sel", Value: "1"}); r.OK || r.Extra["matches"] != float64(2) {
			t.Fatalf("ambiguous select must fail with matches=2: %+v", r)
		}
		if r := send(Command{Action: "html", Selector: ".dup-html"}); r.OK || r.Extra["matches"] != float64(2) {
			t.Fatalf("ambiguous html must fail with matches=2: %+v", r)
		}

		// Negative index fails immediately without mutating.
		if r := send(Command{Action: "click", Selector: ".save", Index: intPtr(-1)}); r.OK {
			t.Fatalf("negative index must fail: %+v", r)
		}
		if c := send(Command{Action: "html", Selector: "#clicked"}); c.Extra["html"] != "none" {
			t.Fatalf("negative index mutated page: %+v", c)
		}

		// Disambiguation with index 0 and 1 works.
		if r := send(Command{Action: "html", Selector: ".dup-html", Index: intPtr(0)}); !r.OK || r.Extra["html"] != "first-html" {
			t.Fatalf("html index 0: %+v", r)
		}
		if r := send(Command{Action: "html", Selector: ".dup-html", Index: intPtr(1)}); !r.OK || r.Extra["html"] != "second-html" {
			t.Fatalf("html index 1: %+v", r)
		}

		// >5 matches cap samples at 5.
		r := send(Command{Action: "click", Selector: ".many"})
		if r.OK || r.Extra["matches"] != float64(7) {
			t.Fatalf("7-match click: %+v", r)
		}
		if samples, _ := r.Extra["samples"].([]any); len(samples) != 5 {
			t.Fatalf("samples len = %d (%+v), want 5", len(samples), samples)
		}

		// clicktext: exact:false without index fails with matches=2 and clicks neither.
		if r := send(Command{Action: "clicktext", Text: "Save", Exact: boolPtr(false)}); r.OK || r.Extra["matches"] != float64(2) {
			t.Fatalf("substring clicktext without index must fail with matches=2: %+v", r)
		}
		if c := send(Command{Action: "html", Selector: "#clicked"}); c.Extra["html"] != "none" {
			t.Fatalf("ambiguous clicktext mutated page: %+v", c)
		}

		// clicktext: exact:false with index=1 clicks "Save and continue".
		if r := send(Command{Action: "clicktext", Text: "Save", Exact: boolPtr(false), Index: intPtr(1)}); !r.OK {
			t.Fatalf("substring clicktext index 1: %+v", r)
		}
		if c := send(Command{Action: "html", Selector: "#clicked"}); c.Extra["html"] != "save-continue" {
			t.Fatalf("clicked = %v, want save-continue", c.Extra["html"])
		}

		// clicktext: omitted exact defaults to true and clicks only "Save".
		if r := send(Command{Action: "clicktext", Text: "Save"}); !r.OK {
			t.Fatalf("default exact clicktext: %+v", r)
		}
		if c := send(Command{Action: "html", Selector: "#clicked"}); c.Extra["html"] != "save" {
			t.Fatalf("clicked = %v, want save", c.Extra["html"])
		}

		// Password inputs in ambiguous samples are masked as (filled) and never leak secret values.
		if r := send(Command{Action: "fillcred", Selector: "#pw1", Field: "pass"}); !r.OK {
			t.Fatalf("fillcred #pw1: %+v", r)
		}
		pwErr := send(Command{Action: "fillcred", Selector: ".dup-pw", Field: "pass"})
		if pwErr.OK || pwErr.Extra["matches"] != float64(2) {
			t.Fatalf("ambiguous password fillcred: %+v", pwErr)
		}
		sampleStr := fmt.Sprint(pwErr.Extra["samples"])
		if strings.Contains(sampleStr, "hunter2") || !strings.Contains(sampleStr, "(filled)") {
			t.Fatalf("password sample leaked or not masked: %s", sampleStr)
		}
	})

	t.Run("text, html, and controls report truncation flags accurately", func(t *testing.T) {
		send(Command{Action: "goto", URL: idp.URL + "/short-text"})
		r := send(Command{Action: "text"})
		if !r.OK {
			t.Fatalf("short text: %+v", r)
		}
		if _, hasTrunc := r.Extra["truncated"]; hasTrunc {
			t.Fatalf("short text must omit truncated: %+v", r)
		}
		if _, hasLen := r.Extra["len"]; hasLen {
			t.Fatalf("short text must omit len: %+v", r)
		}

		send(Command{Action: "goto", URL: idp.URL + "/long-text"})
		r = send(Command{Action: "text"})
		if !r.OK || r.Extra["truncated"] != true {
			t.Fatalf("long text must set truncated:true: %+v", r)
		}
		if gotLen, _ := r.Extra["len"].(float64); gotLen < 3500 {
			t.Fatalf("long text len = %v, want >= 3500", gotLen)
		}
		if len(r.String()) > 3000 {
			t.Fatalf("long text returned %d bytes, want <= 3000", len(r.String()))
		}

		send(Command{Action: "goto", URL: idp.URL + "/long-html"})
		r = send(Command{Action: "html", Selector: "#short"})
		if !r.OK {
			t.Fatalf("short html: %+v", r)
		}
		if _, hasTrunc := r.Extra["truncated"]; hasTrunc {
			t.Fatalf("short html must omit truncated: %+v", r)
		}
		if _, hasLen := r.Extra["len"]; hasLen {
			t.Fatalf("short html must omit len: %+v", r)
		}

		r = send(Command{Action: "html", Selector: "#long"})
		if !r.OK || r.Extra["truncated"] != true {
			t.Fatalf("long html must set truncated:true: %+v", r)
		}
		if gotLen, _ := r.Extra["len"].(float64); gotLen < 7000 {
			t.Fatalf("long html len = %v, want >= 7000", gotLen)
		}
		if h, _ := r.Extra["html"].(string); len(h) > 6000 {
			t.Fatalf("long html returned %d bytes, want <= 6000", len(h))
		}

		// Page 1: only short non-password controls + >70-char password input.
		send(Command{Action: "goto", URL: idp.URL + "/controls-short-pass"})
		longSecret := strings.Repeat("S", 90)
		if fr := send(Command{Action: "fill", Selector: "#pw", Text: longSecret}); !fr.OK {
			t.Fatalf("fill long password: %+v", fr)
		}
		r = send(Command{Action: "controls"})
		if !r.OK {
			t.Fatalf("controls short+pass: %+v", r)
		}
		if _, hasTrunc := r.Extra["truncated"]; hasTrunc {
			t.Fatalf("short controls + long password must omit top-level truncated: %+v", r)
		}
		if strings.Contains(fmt.Sprint(r.Extra["controls"]), longSecret) {
			t.Fatalf("controls leaked password value")
		}
		ctrls, _ := r.Extra["controls"].([]any)
		var sawPW bool
		for _, item := range ctrls {
			m, _ := item.(map[string]any)
			if _, has := m["truncated"]; has {
				t.Fatalf("short/password control must omit truncated: %+v", m)
			}
			if _, has := m["len"]; has {
				t.Fatalf("short/password control must omit len: %+v", m)
			}
			if m["id"] == "pw" {
				sawPW = true
				if m["text"] != "(filled)" {
					t.Fatalf("password text = %v, want (filled)", m["text"])
				}
			}
		}
		if !sawPW {
			t.Fatalf("password control not found in %+v", ctrls)
		}

		// Page 2: includes a >70-char non-password control alongside a short control.
		send(Command{Action: "goto", URL: idp.URL + "/controls-long"})
		r = send(Command{Action: "controls"})
		if !r.OK || r.Extra["truncated"] != true {
			t.Fatalf("long controls must set top-level truncated:true: %+v", r)
		}
		ctrls, _ = r.Extra["controls"].([]any)
		var sawLong, sawShort bool
		for _, item := range ctrls {
			m, _ := item.(map[string]any)
			switch m["id"] {
			case "longbtn":
				sawLong = true
				if m["truncated"] != true || m["len"] != float64(95) {
					t.Fatalf("longbtn metadata = %+v, want truncated:true len:95", m)
				}
				if txt, _ := m["text"].(string); len(txt) != 70 {
					t.Fatalf("longbtn text len = %d, want 70", len(txt))
				}
			case "ok":
				sawShort = true
				if _, has := m["truncated"]; has {
					t.Fatalf("short control must omit truncated: %+v", m)
				}
				if _, has := m["len"]; has {
					t.Fatalf("short control must omit len: %+v", m)
				}
			}
		}
		if !sawLong || !sawShort {
			t.Fatalf("expected both longbtn and ok in %+v", ctrls)
		}
	})

	t.Run("azure confirm watcher variants click confirm and never reject", func(t *testing.T) {
		cases := []struct {
			name     string
			path     string
			match    string
			selector string
		}{
			{"legacy confirm", "/confirm", "trying to sign in", "#idSIButton9"},
			{"approve sign-in", "/confirm-approve", "approve sign-in on another device", `input[value="Approve"]`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				beforeApprove := idp.count("/appverify")
				beforeReject := idp.count("/rejected")
				send(Command{Action: "goto", URL: idp.URL + tc.path})
				txt := send(Command{Action: "text"})
				if !txt.OK || !strings.Contains(strings.ToLower(txt.String()), tc.match) {
					t.Fatalf("text on %s did not match %q: %+v", tc.path, tc.match, txt)
				}
				if r := send(Command{Action: "click", Selector: tc.selector}); !r.OK {
					t.Fatalf("click %s: %+v", tc.selector, r)
				}
				if r := send(Command{Action: "waiturl", Pattern: `/appverify$`, MS: 5000}); !r.OK {
					t.Fatalf("waiturl /appverify: %+v", r)
				}
				if got := idp.count("/appverify"); got != beforeApprove+1 {
					t.Fatalf("/appverify hits = %d, want %d", got, beforeApprove+1)
				}
				if got := idp.count("/rejected"); got != beforeReject {
					t.Fatalf("/rejected hits = %d, want %d (reject button must never be clicked)", got, beforeReject)
				}
			})
		}
	})

	t.Run("status answers while an action holds the page", func(t *testing.T) {
		send(Command{Action: "goto", URL: idp.URL + "/password"})
		held := make(chan Result, 1)
		go func() {
			r, _ := c.Send(ctx, "work", Command{Action: "waiturl", Pattern: "never-matches", MS: 4000})
			held <- r
		}()
		time.Sleep(300 * time.Millisecond)
		start := time.Now()
		row := workRow(t, c.Status(ctx))
		if took := time.Since(start); took > 2*time.Second || row.Page != idp.URL+"/password" {
			t.Fatalf("status blocked %s or wrong page: %+v", took, row)
		}
		if r := <-held; r.OK || r.URL != idp.URL+"/password" {
			t.Fatalf("waiturl: %+v", r)
		}
	})

	t.Run("park, then whoami probes without moving the page", func(t *testing.T) {
		if r, _ := c.Park(ctx, "work"); r.URL != "about:blank" {
			t.Fatalf("park: %+v", r)
		}
		row := workRow(t, c.Status(ctx))
		if row.Page != "about:blank" || row.Challenge || row.PageError != "" {
			t.Fatalf("parked status: %+v", row)
		}
		me := idp.count("/api/v1/users/me")
		who, err := c.Whoami(ctx, "work")
		if err != nil || who.Live || who.Reason != "Invalid session" {
			t.Fatalf("before sign-in: %+v %v", who, err)
		}
		if idp.count("/api/v1/users/me") != me+1 {
			t.Fatal("whoami did not ask the IdP exactly once")
		}
		if r := send(Command{Action: "text"}); r.URL != "about:blank" {
			t.Fatalf("whoami moved the page to %q", r.URL)
		}
	})

	t.Run("login lands, state, park, whoami", func(t *testing.T) {
		send(Command{Action: "goto", URL: idp.URL + "/signin"})
		if _, err := c.Whoami(ctx, "work"); err == nil || !strings.Contains(err.Error(), "park the lane") {
			t.Fatalf("whoami before park must be refused: %v", err)
		}
		r := send(Command{Action: "state"})
		if b, _ := r.Extra["bytes"].(float64); !r.OK || b < 50 {
			t.Fatalf("state: %+v", r)
		}
		if st, err := os.Stat(PathsFor(state, "work").Session); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("session file must be 0600: %v", err)
		}
		if _, err := c.Park(ctx, "work"); err != nil {
			t.Fatal(err)
		}
		who, err := c.Whoami(ctx, "work")
		if err != nil || !who.Live || who.Login != "alice@example.com" {
			t.Fatalf("after sign-in: %+v %v", who, err)
		}
	})

	if r := send(Command{Action: "quit"}); !r.OK {
		t.Fatalf("quit: %+v", r)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("serve did not exit after quit")
	}
	cancel()
	if _, err := c.Ping(ctx, "work"); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("ping after quit: %v", err)
	}
	if row := workRow(t, c.Status(ctx)); row.PID != 0 || row.Page != "" || !strings.HasPrefix(row.Session, "saved ") {
		t.Fatalf("stopped status: %+v", row)
	}

	t.Run("a restarted lane comes back warm from the saved session", func(t *testing.T) {
		cancel, done := startServe(t, cfg, state)
		defer func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("serve cleanup: %v", err)
			}
		}()
		who, err := c.Whoami(ctx, "work")
		if err != nil || !who.Live {
			t.Fatalf("restart lost the session: %+v %v", who, err)
		}
	})
}

func TestProbeStartsThePinnedBrowser(t *testing.T) {
	requireBrowser(t)
	detail, err := Probe(90*time.Second, nil)
	if err != nil || !strings.Contains(detail, "driver "+DriverVersion()+", chromium ") {
		t.Fatalf("probe: %q %v", detail, err)
	}
	t.Run("a missing browser is a clear failure", func(t *testing.T) {
		t.Setenv("PLAYWRIGHT_BROWSERS_PATH", t.TempDir())
		_, err := Probe(90*time.Second, nil)
		if err == nil || !strings.Contains(err.Error(), "runtime file missing: browser/") || strings.Contains(err.Error(), "npx") {
			t.Fatalf("got %v", err)
		}
	})
}
