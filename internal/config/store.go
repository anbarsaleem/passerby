package config

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/anbarsaleem/passerby/internal/core"
)

// Sentinel errors. Test for them with errors.Is.
var (
	ErrUnknownServer = errors.New("no saved server has this name")
	ErrNoDefault     = errors.New("no default server is set")
	ErrNoCredential  = errors.New("there is no saved credential for this server, sign in again")
)

// Store reads and changes the saved servers. It is safe for concurrent use.
//
// Server details are as they were at Open, or at the last Load or change made
// through this Store. Credentials are only returned by Load and never kept.
type Store struct {
	dir string

	mu  sync.Mutex
	cfg settings
}

// Open loads the saved servers. Nothing is created until the first Save.
func Open(getenv func(string) string) (*Store, error) {
	dir, err := configDir(runtime.GOOS, getenv)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir}
	root, err := openDir(dir, ownerWrites)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	defer closeQuietly(root)
	s.cfg, err = loadSettings(root)
	return s, err
}

func configDir(goos string, getenv func(string) string) (string, error) {
	absolute := func(variable string) (string, error) {
		dir := getenv(variable)
		if dir != "" && !filepath.IsAbs(dir) {
			return "", fmt.Errorf("%s must be an absolute path", variable)
		}
		return dir, nil
	}
	if dir, err := absolute("PASSERBY_CONFIG_DIR"); dir != "" || err != nil {
		return dir, err
	}
	home, sub := "HOME", ".config"
	switch goos {
	case "windows":
		home, sub = "AppData", ""
	case "darwin", "ios":
		sub = filepath.Join("Library", "Application Support")
	}
	if dir, err := absolute("XDG_CONFIG_HOME"); err != nil {
		return "", err
	} else if dir != "" {
		return filepath.Join(dir, "passerby"), nil
	}
	dir, err := absolute(home)
	if err != nil {
		return "", err
	}
	if dir == "" {
		return "", fmt.Errorf("cannot find the settings folder: set %s or PASSERBY_CONFIG_DIR", home)
	}
	return filepath.Join(dir, sub, "passerby"), nil
}

// Servers returns the saved servers sorted by name.
func (s *Store) Servers() []Server {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.cfg.Servers)
}

// Server returns one server, or ErrUnknownServer.
func (s *Store) Server(name string) (Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.cfg.index(name); i >= 0 {
		return s.cfg.Servers[i], nil
	}
	return Server{}, ErrUnknownServer
}

// Default returns the default server, or ErrNoDefault.
func (s *Store) Default() (Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.cfg.index(s.cfg.Default); i >= 0 {
		return s.cfg.Servers[i], nil
	}
	return Server{}, ErrNoDefault
}

// SetDefault makes a saved server the default.
func (s *Store) SetDefault(name string) error {
	return s.change(func(root *os.Root, cfg *settings) error {
		if cfg.index(name) < 0 {
			return ErrUnknownServer
		}
		cfg.Default = name
		return saveSettings(root, *cfg)
	})
}

// SetHealthURL changes only the health address of a saved server. Empty removes it.
func (s *Store) SetHealthURL(name, address string) error {
	return s.change(func(root *os.Root, cfg *settings) error {
		i := cfg.index(name)
		if i < 0 {
			return ErrUnknownServer
		}
		server := cfg.Servers[i]
		server.HealthURL = address
		server, err := server.clean()
		if err != nil {
			return err
		}
		cfg.Servers[i] = server
		return saveSettings(root, *cfg)
	})
}

// Save adds a server or replaces the one with the same name. The first server
// becomes the default. An empty DeviceID keeps the saved one or makes a new one.
func (s *Store) Save(server Server, credential core.Credential) error {
	if err := checkCredential(credential); err != nil {
		return err
	}
	return s.change(func(root *os.Root, cfg *settings) error {
		i := cfg.index(server.Name)
		if server.DeviceID == "" {
			if i >= 0 {
				server.DeviceID = cfg.Servers[i].DeviceID
			} else {
				server.DeviceID = NewDeviceID()
			}
		}
		server, err := server.clean()
		if err != nil {
			return err
		}
		credentials, err := loadCredentials(root)
		if err != nil {
			return err
		}
		if len(cfg.Servers) == 0 {
			cfg.Default = server.Name
		}
		if i >= 0 {
			cfg.Servers[i] = server
		} else {
			cfg.Servers = append(cfg.Servers, server)
			cfg.sort()
		}
		// A crash between the two writes must not leave a token nobody knows about.
		// An old token cannot reach a new address, see matches.
		if err := saveSettings(root, *cfg); err != nil {
			return err
		}
		credentials[server.Name] = savedCredential{
			Credential: credential, url: server.URL, serverID: server.ServerID, allowInsecure: server.AllowInsecure,
		}
		return saveCredentials(root, credentials)
	})
}

// Remove forgets a server and its credential. If it was the default, there is
// no default until one is chosen. It does not sign out on the server. A leftover
// credential is deleted even if the server itself is unknown.
func (s *Store) Remove(name string) error {
	return s.change(func(root *os.Root, cfg *settings) error {
		credentials, err := loadCredentials(root)
		if err != nil {
			return err
		}
		if _, ok := credentials[name]; ok {
			delete(credentials, name)
			if err := saveCredentials(root, credentials); err != nil {
				return err
			}
		}
		i := cfg.index(name)
		if i < 0 {
			return ErrUnknownServer
		}
		cfg.Servers = slices.Delete(cfg.Servers, i, i+1)
		if cfg.Default == name {
			cfg.Default = ""
		}
		return saveSettings(root, *cfg)
	})
}

// CheckWritable makes the settings folder if there is none, and fails if nothing
// can be saved there.
func (s *Store) CheckWritable() error {
	return s.change(func(*os.Root, *settings) error { return nil })
}

func credentialFor(root *os.Root, server Server) (core.Credential, error) {
	credentials, err := loadCredentials(root)
	if err != nil {
		return core.Credential{}, err
	}
	// Never send a token to an address it was not saved for.
	saved, ok := credentials[server.Name]
	if !ok || !saved.matches(server) {
		return core.Credential{}, ErrNoCredential
	}
	return saved.Credential, nil
}

// Load reads the newest version of a server and its credential from disk. Use the
// returned Server with the credential, not one read earlier.
func (s *Store) Load(name string) (Server, core.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := openDir(s.dir, ownerOnly)
	if errors.Is(err, fs.ErrNotExist) {
		return Server{}, core.Credential{}, ErrUnknownServer
	}
	if err != nil {
		return Server{}, core.Credential{}, err
	}
	defer closeQuietly(root)

	server, credential, err := s.loadPair(root, name)
	if errors.Is(err, ErrNoCredential) {
		// Another process may be halfway through a save. The lock cannot be taken
		// in a read-only folder, but nobody saves there either.
		if unlock, lockErr := acquireLock(root, lockWait); lockErr == nil {
			defer unlock()
			server, credential, err = s.loadPair(root, name)
		}
	}
	if err != nil {
		return Server{}, core.Credential{}, err
	}
	return server, credential, nil
}

func (s *Store) loadPair(root *os.Root, name string) (Server, core.Credential, error) {
	cfg, err := loadSettings(root)
	if err != nil {
		return Server{}, core.Credential{}, err
	}
	s.cfg = cfg
	i := cfg.index(name)
	if i < 0 {
		return Server{}, core.Credential{}, ErrUnknownServer
	}
	credential, err := credentialFor(root, cfg.Servers[i])
	return cfg.Servers[i], credential, err
}

// lockWait is far longer than a save takes.
const lockWait = 10 * time.Second

// change runs f on the newest settings while holding the lock between processes.
func (s *Store) change(f func(*os.Root, *settings) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("create the settings folder: %w", err)
	}
	root, err := openDir(s.dir, ownerOnly)
	if err != nil {
		return err
	}
	defer closeQuietly(root)

	unlock, err := acquireLock(root, lockWait)
	if err != nil {
		return err
	}
	defer unlock()
	removeStaleTemps(root)

	cfg, err := loadSettings(root)
	if err != nil {
		return err
	}
	err = f(root, &cfg)
	// A failed change may still have written the settings, so look again.
	if current, loadErr := loadSettings(root); loadErr == nil {
		s.cfg = current
	}
	return err
}

func (c settings) index(name string) int {
	return slices.IndexFunc(c.Servers, func(s Server) bool { return s.Name == name })
}

func (c settings) sort() {
	slices.SortFunc(c.Servers, func(a, b Server) int { return cmp.Compare(a.Name, b.Name) })
}
