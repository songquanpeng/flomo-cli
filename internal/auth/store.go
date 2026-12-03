package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"github.com/google/uuid"
)

var ErrNotLoggedIn = errors.New("not logged in; run `flomo login` first")

type Credentials struct {
	AccessToken     string    `json:"access_token"`
	RefreshToken    string    `json:"refresh_token,omitempty"`
	AccessExpiresAt int64     `json:"access_expires_at,omitempty"`
	APIBase         string    `json:"api_base,omitempty"`
	DeviceID        string    `json:"device_id"`
	Account         string    `json:"account,omitempty"`
	LoggedInAt      time.Time `json:"logged_in_at"`
}

type Store struct{ path string }

func NewStore(path string) *Store { return &Store{path: path} }

func (s *Store) Load() (Credentials, error) {
	if token := os.Getenv("FLOMO_TOKEN"); token != "" {
		return Credentials{AccessToken: token, DeviceID: envDeviceID()}, nil
	}
	return s.loadFile()
}

func (s *Store) loadFile() (Credentials, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return Credentials{}, ErrNotLoggedIn
	}
	if err != nil {
		return Credentials{}, fmt.Errorf("read credentials: %w", err)
	}
	var credentials Credentials
	if err := json.Unmarshal(b, &credentials); err != nil {
		return Credentials{}, fmt.Errorf("decode credentials: %w", err)
	}
	if credentials.AccessToken == "" {
		return Credentials{}, ErrNotLoggedIn
	}
	if credentials.DeviceID == "" {
		credentials.DeviceID = uuid.NewString()
	}
	return credentials, nil
}

func (s *Store) Save(ctx context.Context, credentials Credentials) error {
	return s.withLock(ctx, func() error { return s.saveFile(credentials) })
}

// Update reads and saves under the same lock to serialize token rotation with
// other refreshes, logins, and logouts using this credential file.
func (s *Store) Update(ctx context.Context, update func(Credentials) (Credentials, error)) (Credentials, error) {
	var result Credentials
	err := s.withLock(ctx, func() error {
		current, err := s.loadFile()
		if err != nil {
			return err
		}
		result, err = update(current)
		if err != nil || result == current {
			return err
		}
		return s.saveFile(result)
	})
	return result, err
}

func (s *Store) withLock(ctx context.Context, action func() error) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create credentials directory: %w", err)
	}
	lock := flock.New(s.path+".lock", flock.SetPermissions(0o600))
	locked, err := lock.TryLockContext(ctx, 100*time.Millisecond)
	if err != nil {
		return fmt.Errorf("lock credentials: %w", err)
	}
	if !locked {
		return ctx.Err()
	}
	defer lock.Unlock()
	return action()
}

func (s *Store) saveFile(credentials Credentials) error {
	if credentials.AccessToken == "" {
		return errors.New("empty access token")
	}
	if credentials.DeviceID == "" {
		credentials.DeviceID = uuid.NewString()
	}
	if credentials.LoggedInAt.IsZero() {
		credentials.LoggedInAt = time.Now()
	}
	b, err := json.MarshalIndent(credentials, "", "  ")
	if err != nil {
		return fmt.Errorf("encode credentials: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".auth-*")
	if err != nil {
		return fmt.Errorf("create temporary credentials: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("protect credentials: %w", err)
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("write credentials: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close credentials: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("save credentials: %w", err)
	}
	return nil
}

func (s *Store) Delete(ctx context.Context) error {
	return s.withLock(ctx, func() error {
		err := os.Remove(s.path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("delete credentials: %w", err)
		}
		return nil
	})
}

func envDeviceID() string {
	if id := os.Getenv("FLOMO_DEVICE_ID"); id != "" {
		return id
	}
	return "flomo-cli"
}
