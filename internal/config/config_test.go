package config

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/anbarsaleem/passerby/internal/core"
)

const token = "fake-fake-fake-hunter2"

// TestMain lets the test binary act as another passerby process.
func TestMain(m *testing.M) {
	dir, name := os.Getenv("CONFIG_TEST_DIR"), os.Getenv("CONFIG_TEST_SAVE")
	if name == "" {
		os.Exit(m.Run())
	}
	if name == "crash" {
		root, err := openDir(dir, ownerOnly)
		if err == nil {
			_, err = acquireLock(root, lockWait)
		}
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0) // Without unlocking.
	}
	for i := range 5 {
		s, err := Open(envFor(dir))
		if err == nil {
			err = s.Save(testServer(fmt.Sprintf("%s-%d", name, i)), testCredential())
		}
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
	}
	os.Exit(0)
}

func envFor(dir string) func(string) string {
	return func(key string) string { return map[string]string{"PASSERBY_CONFIG_DIR": dir}[key] }
}

func testServer(name string) Server {
	return Server{Name: name, URL: "https://jellyfin.example.com", ServerID: "server-1", UserName: "alex"}
}

func testCredential() core.Credential {
	return core.Credential{Kind: core.CredentialUserToken, Token: core.NewSecret(token)}
}

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(envFor(dir))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// saved returns a folder with the given servers in it.
func saved(t *testing.T, names ...string) (string, *Store) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "passerby")
	s := open(t, dir)
	for _, name := range names {
		must(t, s.Save(testServer(name), testCredential()))
	}
	return dir, s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs Unix permissions and symlinks")
	}
}

func assertNoToken(t *testing.T, where, text string) {
	t.Helper()
	if strings.Contains(text, "hunter2") {
		t.Errorf("%s contains the token: %s", where, text)
	}
}

func names(s *Store) string {
	var out []string
	for _, server := range s.Servers() {
		out = append(out, server.Name)
	}
	return strings.Join(out, " ")
}

func TestSaveAndReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "passerby")
	s := open(t, dir)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("Open must not create anything")
	}
	server := testServer("home")
	server.URL, server.UserName = "HTTP://Jellyfin.example.com:8096/media//", "al\x1b[31mex"
	server.AllowInsecure, server.HealthURL = true, "http://192.0.2.1:9000/healthz"
	must(t, s.Save(server, testCredential()))
	must(t, s.Save(testServer("attic"), core.Credential{Kind: core.CredentialAPIKey, Token: core.NewSecret(token)}))

	s = open(t, dir)
	if names(s) != "attic home" {
		t.Errorf("servers = %s", names(s))
	}
	got, err := s.Server("home")
	must(t, err)
	if !strings.HasPrefix(got.DeviceID, "passerby-") {
		t.Errorf("device ID = %q", got.DeviceID)
	}
	server.URL, server.UserName, server.DeviceID = "http://jellyfin.example.com:8096/media", "alex", got.DeviceID
	if got != server {
		t.Errorf("got %+v, want %+v", got, server)
	}
	_, c, err := s.Load("attic")
	must(t, err)
	if c.Kind != core.CredentialAPIKey || c.Token.Reveal() != token {
		t.Error("the credential did not survive")
	}

	// Saving again keeps the device ID.
	server.DeviceID = ""
	must(t, s.Save(server, testCredential()))
	if again, _ := s.Server("home"); again != got {
		t.Errorf("got %+v, want %+v", again, got)
	}
}

func TestDefaultRules(t *testing.T) {
	dir, s := saved(t, "b", "a")
	check := func(want string) {
		t.Helper()
		for _, s := range []*Store{s, open(t, dir)} {
			got, err := s.Default()
			if got.Name != want || (want == "") != errors.Is(err, ErrNoDefault) {
				t.Errorf("default = %q, %v, want %q", got.Name, err, want)
			}
		}
	}
	check("b")
	must(t, s.SetDefault("a"))
	check("a")
	if err := s.SetDefault("nope"); !errors.Is(err, ErrUnknownServer) {
		t.Errorf("err = %v", err)
	}
	must(t, s.Remove("a"))
	check("")
	must(t, s.Save(testServer("c"), testCredential()))
	check("")
	must(t, s.Remove("b"))
	must(t, s.Remove("c"))
	must(t, s.Save(testServer("d"), testCredential()))
	check("d")
}

func TestRemoveDeletesCredential(t *testing.T) {
	dir, s := saved(t, "home")
	must(t, s.Remove("home"))
	data, err := os.ReadFile(filepath.Join(dir, credentialsFile))
	must(t, err)
	assertNoToken(t, credentialsFile, string(data))
	if _, _, err := s.Load("home"); !errors.Is(err, ErrUnknownServer) {
		t.Errorf("err = %v", err)
	}
	if err := s.Remove("home"); !errors.Is(err, ErrUnknownServer) {
		t.Errorf("err = %v", err)
	}
}

// A crash between the two writes of Save leaves new settings with the old token.
func TestCredentialNeedsMatchingServer(t *testing.T) {
	for old, changed := range map[string]string{
		`"server_id": "server-1"`:      `"server_id": "server-2"`,
		"https://jellyfin.example.com": "http://jellyfin.example.com",
		`"user_name"`:                  `"allow_insecure": true, "user_name"`,
	} {
		dir, _ := saved(t, "home")
		path := filepath.Join(dir, settingsFile)
		data, err := os.ReadFile(path)
		must(t, err)
		must(t, os.WriteFile(path, bytes.Replace(data, []byte(old), []byte(changed), 1), 0o600))
		s := open(t, dir)
		if _, c, err := s.Load("home"); !errors.Is(err, ErrNoCredential) || !c.Token.IsEmpty() {
			t.Errorf("%s: Load: %v", changed, err)
		}
	}
}

func TestStaleStore(t *testing.T) {
	dir, stale := saved(t, "home")
	moved := testServer("home")
	moved.URL = "https://new.example.com"
	must(t, open(t, dir).Save(moved, testCredential()))
	server, c, err := stale.Load("home")
	must(t, err)
	if server.URL != moved.URL || c.Token.Reveal() != token {
		t.Errorf("got %+v", server)
	}
	if known, _ := stale.Server("home"); known != server {
		t.Errorf("Load must refresh the store, got %+v", known)
	}
	if _, _, err := stale.Load("nope"); !errors.Is(err, ErrUnknownServer) {
		t.Errorf("err = %v", err)
	}
}

func TestLoadDuringSaves(t *testing.T) {
	dir, writer := saved(t, "home")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 50 {
			server := testServer("home")
			server.URL = fmt.Sprintf("https://s%d.example.com", i)
			credential := core.Credential{Kind: core.CredentialAPIKey, Token: core.NewSecret(server.URL)}
			if err := writer.Save(server, credential); err != nil {
				t.Error(err)
			}
		}
	}()
	s := open(t, dir)
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}
		server, c, err := s.Load("home")
		if err != nil {
			t.Error(err)
		} else if c.Kind == core.CredentialAPIKey && c.Token.Reveal() != server.URL {
			t.Errorf("a token for another address came with %s", server.URL)
		}
	}
}

func TestRemoveAfterSettingsWereMovedAway(t *testing.T) {
	dir, _ := saved(t, "home", "other")
	must(t, os.Rename(filepath.Join(dir, settingsFile), filepath.Join(dir, "old.json")))
	if err := open(t, dir).Remove("home"); !errors.Is(err, ErrUnknownServer) {
		t.Errorf("err = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, credentialsFile))
	must(t, err)
	if bytes.Contains(data, []byte(`"home"`)) || !bytes.Contains(data, []byte(`"other"`)) {
		t.Error("only the removed server's credential must go")
	}
}

func TestSaveRejects(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "passerby")
	s := open(t, dir)
	for what, edit := range map[string]func(*Server, *core.Credential){
		"empty name":        func(s *Server, _ *core.Credential) { s.Name = "" },
		"long name":         func(s *Server, _ *core.Credential) { s.Name = strings.Repeat("a", 41) },
		"path in name":      func(s *Server, _ *core.Credential) { s.Name = "../x" },
		"newline in name":   func(s *Server, _ *core.Credential) { s.Name = "home\n" },
		"bad URL":           func(s *Server, _ *core.Credential) { s.URL = "jellyfin.example.com" },
		"bad health URL":    func(s *Server, _ *core.Credential) { s.HealthURL = "ftp://192.0.2.1" },
		"no server ID":      func(s *Server, _ *core.Credential) { s.ServerID = "" },
		"bad device ID":     func(s *Server, _ *core.Credential) { s.DeviceID = "a b" },
		"no token":          func(_ *Server, c *core.Credential) { c.Token = core.Secret{} },
		"unknown kind":      func(_ *Server, c *core.Credential) { c.Kind = "" },
		"newline in token":  func(_ *Server, c *core.Credential) { c.Token = core.NewSecret(token + "\r\nX: y") },
		"token is too long": func(_ *Server, c *core.Credential) { c.Token = core.NewSecret(strings.Repeat(token, 500)) },
	} {
		server, credential := testServer("home"), testCredential()
		edit(&server, &credential)
		err := s.Save(server, credential)
		if err == nil {
			t.Errorf("%s: accepted", what)
			continue
		}
		assertNoToken(t, what, err.Error())
	}
	if len(s.Servers()) != 0 {
		t.Error("something was saved")
	}
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://jellyfin.example.com/":        "https://jellyfin.example.com",
		"http://[2001:db8::1]:8096/base/":      "http://[2001:db8::1]:8096/base",
		"HTTPS://JELLYFIN.example.com/Base":    "https://jellyfin.example.com/Base",
		"":                                     "",
		"jellyfin.example.com":                 "",
		"ftp://jellyfin.example.com":           "",
		"https:jellyfin.example.com":           "",
		"https://":                             "",
		"https://:8096":                        "",
		"https://jellyfin.example.com:":        "",
		"https://jellyfin.example.com:0":       "",
		"https://jellyfin.example.com:70000":   "",
		"https://alex:hunter2@example.com":     "",
		"https://alex:hunter2@exa mple.com":    "",
		"https://jellyfin.example.com?":        "",
		"https://jellyfin.example.com?a=b":     "",
		"https://jellyfin.example.com/#":       "",
		"https://jellyfin.example.com/\x1b[1m": "",
	} {
		got, err := NormalizeURL(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q = %q, %v", in, got, err)
		}
		if err != nil {
			assertNoToken(t, "error", err.Error())
		}
	}
}

func TestConfigDir(t *testing.T) {
	skipOnWindows(t)
	for _, tt := range []struct {
		goos, own, xdg, home, want string
	}{
		{"linux", "/own", "/xdg", "/home/alex", "/own"},
		{"linux", "", "/xdg", "/home/alex", "/xdg/passerby"},
		{"linux", "", "", "/home/alex", "/home/alex/.config/passerby"},
		{"darwin", "", "", "/Users/alex", "/Users/alex/Library/Application Support/passerby"},
		{"darwin", "", "/xdg", "/Users/alex", "/xdg/passerby"},
		{"linux", "relative", "/xdg", "/home/alex", ""},
		{"linux", "", "relative", "/home/alex", ""},
		{"linux", "", "", "", ""},
	} {
		env := map[string]string{"PASSERBY_CONFIG_DIR": tt.own, "XDG_CONFIG_HOME": tt.xdg, "HOME": tt.home}
		got, err := configDir(tt.goos, func(k string) string { return env[k] })
		if got != tt.want || (err == nil) != (tt.want != "") {
			t.Errorf("%+v: got %q, %v", tt, got, err)
		}
	}
	got, err := configDir("windows", func(k string) string { return map[string]string{"AppData": "/data"}[k] })
	if got != "/data/passerby" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestTokenStaysInCredentialsFile(t *testing.T) {
	dir, s := saved(t, "home")
	entries, err := os.ReadDir(dir)
	must(t, err)
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		must(t, err)
		if e.Name() == credentialsFile {
			if !bytes.Contains(data, []byte(token)) {
				t.Error("the token was not saved")
			}
			continue
		}
		assertNoToken(t, e.Name(), string(data))
	}

	root, err := openDir(dir, ownerOnly)
	must(t, err)
	defer closeQuietly(root)
	credentials, err := loadCredentials(root)
	must(t, err)
	_, c, err := s.Load("home")
	must(t, err)
	var b bytes.Buffer
	for _, v := range []any{s, s.cfg, c, credentials} {
		fmt.Fprintf(&b, "%v %+v %#v\n", v, v, v)
		slog.New(slog.NewTextHandler(&b, nil)).Info("x", "v", v)
		slog.New(slog.NewJSONHandler(&b, nil)).Info("x", "v", v)
	}
	assertNoToken(t, "output", b.String())
}

func TestDamagedAndFutureFiles(t *testing.T) {
	entry := `{"version":1,"credentials":{"home":{"url":"https://jellyfin.example.com","server_id":"server-1","kind":"%s","token":"%s"}}}`
	server := `{"name":"home","url":"https://jellyfin.example.com","server_id":"s","device_id":"d"}`
	for _, tt := range []struct{ file, content, want string }{
		{credentialsFile, "", "damaged"},
		{credentialsFile, "null", "damaged"},
		{credentialsFile, `{"credentials":{}}`, "damaged"},
		{credentialsFile, token, "damaged"},
		{credentialsFile, `{"version":1,"credentials":"` + token + `"}`, "damaged"},
		{credentialsFile, `{"version":1,"` + token + `":1}`, "damaged"},
		{credentialsFile, fmt.Sprintf(entry, token, "x"), "damaged"},
		{credentialsFile, fmt.Sprintf(entry, "api-key", token+" "), "damaged"},
		{credentialsFile, fmt.Sprintf(entry, "api-key", token)[:80], "damaged"},
		{credentialsFile, `{"version":2,"other":"` + token + `"}`, "newer version"},
		{credentialsFile, strings.Repeat(" ", maxFile+1), "too large"},
		{settingsFile, "{", "damaged"},
		{settingsFile, `{"version":1,"token":"` + token + `"}`, "damaged"},
		{settingsFile, `{"version":2}`, "newer version"},
		{settingsFile, `{"version":1,"default":"` + token + `"}`, "default server"},
		{settingsFile, `{"version":1,"servers":[` + server + "," + server + `]}`, "number 2: the name is used twice"},
		{settingsFile, `{"version":1,"servers":[{"name":"` + token + ` "}]}`, "number 1"},
	} {
		dir, s := saved(t, "home")
		path := filepath.Join(dir, tt.file)
		must(t, os.WriteFile(path, []byte(tt.content), 0o600))
		var err error
		if tt.file == settingsFile {
			_, err = Open(envFor(dir))
		} else {
			_, _, err = s.Load("home")
		}
		for _, err := range []error{err, s.Save(testServer("new"), testCredential()), s.Remove("home")} {
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), path) {
				t.Errorf("%.60q: err = %v", tt.content, err)
				continue
			}
			assertNoToken(t, "error", err.Error())
		}
		if data, _ := os.ReadFile(path); string(data) != tt.content {
			t.Errorf("%.60q was overwritten", tt.content)
		}
	}
}

func TestStaleTempFiles(t *testing.T) {
	dir, s := saved(t, "home")
	stale := filepath.Join(dir, ".credentials.json.ABC.tmp")
	other := filepath.Join(dir, "notes.tmp")
	must(t, os.WriteFile(stale, []byte(token), 0o600))
	must(t, os.WriteFile(other, nil, 0o600))
	must(t, s.Save(testServer("two"), testCredential()))
	entries, err := os.ReadDir(dir)
	must(t, err)
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != ".lock config.json credentials.json notes.tmp" {
		t.Errorf("files = %v", got)
	}
}

func TestConcurrentGoroutines(t *testing.T) {
	dir, shared := saved(t)
	var wg sync.WaitGroup
	for i := range 20 {
		s := shared
		if i%2 == 0 {
			s = open(t, dir)
		}
		wg.Go(func() {
			name := fmt.Sprintf("s%d", i)
			if err := s.Save(testServer(name), testCredential()); err != nil {
				t.Error(err)
			}
			if _, _, err := s.Load(name); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	assertAll(t, dir, 20)
}

func TestConcurrentProcesses(t *testing.T) {
	dir, _ := saved(t)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			if out, err := child(dir, fmt.Sprintf("p%d", i)).CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, out)
			}
		})
	}
	wg.Wait()
	assertAll(t, dir, 20)
}

func assertAll(t *testing.T, dir string, want int) {
	t.Helper()
	s := open(t, dir)
	if got := len(s.Servers()); got != want {
		t.Errorf("%d servers, want %d", got, want)
	}
	for _, server := range s.Servers() {
		if _, _, err := s.Load(server.Name); err != nil {
			t.Errorf("%s: %v", server.Name, err)
		}
	}
}

func child(dir, name string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "CONFIG_TEST_DIR="+dir, "CONFIG_TEST_SAVE="+name)
	return cmd
}

func TestLock(t *testing.T) {
	dir, s := saved(t, "home")
	if out, err := child(dir, "crash").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	must(t, s.SetDefault("home")) // The dead process no longer holds the lock.

	root, err := openDir(dir, ownerOnly)
	must(t, err)
	defer closeQuietly(root)
	unlock, err := acquireLock(root, 0)
	must(t, err)
	if _, err := acquireLock(root, 0); err == nil {
		t.Error("the lock was taken twice")
	}
	unlock()
	unlock, err = acquireLock(root, 0)
	must(t, err)
	unlock()
}

func TestSetHealthURLTouchesNothingElse(t *testing.T) {
	dir, s := saved(t, "home", "other")
	before, _, err := s.Load("home")
	must(t, err)
	secrets, err := os.ReadFile(filepath.Join(dir, credentialsFile))
	must(t, err)
	info, err := os.Stat(filepath.Join(dir, credentialsFile))
	must(t, err)

	// Another process changes the server in between.
	newer := before
	newer.UserName = "sam"
	must(t, open(t, dir).change(func(root *os.Root, cfg *settings) error {
		cfg.Servers[cfg.index("home")] = newer
		return saveSettings(root, *cfg)
	}))
	must(t, s.SetHealthURL("home", "http://127.0.0.1:8098/healthz"))
	newer.HealthURL = "http://127.0.0.1:8098/healthz"
	if got, _, err := open(t, dir).Load("home"); err != nil || got != newer {
		t.Errorf("got %+v, want %+v, %v", got, newer, err)
	}
	after, err := os.Stat(filepath.Join(dir, credentialsFile))
	must(t, err)
	if now, err := os.ReadFile(filepath.Join(dir, credentialsFile)); err != nil || !bytes.Equal(now, secrets) || !os.SameFile(info, after) {
		t.Error("the credentials were written again")
	}
	if err := s.SetHealthURL("home", "nonsense"); err == nil {
		t.Error("nonsense was saved")
	}
	if err := s.SetHealthURL("nobody", ""); !errors.Is(err, ErrUnknownServer) {
		t.Errorf("unknown server: %v", err)
	}
	must(t, s.SetHealthURL("home", ""))
	if got, err := s.Server("home"); err != nil || got.HealthURL != "" {
		t.Errorf("not removed: %+v, %v", got, err)
	}
}
