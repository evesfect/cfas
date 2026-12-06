package main

import (
	"crypto/sha256"

	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func checkoutRoot(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for ; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return filepath.EvalSymlinks(dir)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if filepath.Dir(dir) == dir {
			return "", nil
		}
	}
}

// Workreg owns the binding; this per-user marker remembers opt-in during outages.
func (c cli) enrollmentPath(root, kind, session string) string {
	key := sha256.Sum256([]byte(root + "\x00" + kind + "\x00" + session))
	return filepath.Join(dataDir(c.getenv), "hook-sessions", fmt.Sprintf("%x", key))
}

func currentCheckout() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	root, err := checkoutRoot(dir)
	if err == nil && root == "" {
		err = fmt.Errorf("run CFAS from its Git checkout")
	}
	return root, err
}

func verifyCheckout(service, root, served string) error {
	if !filepath.IsAbs(served) {
		return fmt.Errorf("%s does not report its checkout; update and restart CFAS", service)
	}
	if !sameDir(root, served) {
		return fmt.Errorf("%s serves a different checkout (%s), not %s", service, served, root)
	}
	return nil
}

func (c cli) verifyWorkreg(root string) error {
	r, err := c.client.ListProjectsWithResponse(c.ctx)
	if err != nil {
		return errWorkregDown
	}
	if r.JSON200 == nil {
		return fmt.Errorf("workreg could not report its checkout (HTTP %d)", r.StatusCode())
	}
	projects := *r.JSON200
	if len(projects) != 1 {
		return fmt.Errorf("workreg did not report exactly one checkout")
	}
	return verifyCheckout("workreg", root, projects[0].Repo)
}

func saveEnrollment(path, id string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(id), 0o600)
}

func lockEnrollment(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// Keep the lock file: replacing it could let two processes lock different
	// files for the same key. Closing the handle (even on exit) releases it.
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := tryLockFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock hook enrollment; retry when any other registration command finishes: %w", err)
	}
	return f, nil
}

func clearEnrollment(path, id string) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || id != "" && string(data) != id {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
