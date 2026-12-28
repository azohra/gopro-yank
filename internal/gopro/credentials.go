package gopro

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const credentialScannerMaxBytes = 256 * 1024

// DefaultEnvFile returns the per-user path where GoPro credentials are stored.
func DefaultEnvFile() string {
	config, err := os.UserConfigDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		config = filepath.Join(home, ".config")
	}
	return filepath.Join(config, "gopro-yank", ".env")
}

// ParseCredential extracts a named cookie value from a raw token, Cookie header, or semicolon-delimited string.
func ParseCredential(value, name string) string {
	value = strings.TrimSpace(value)
	for _, fragment := range strings.FieldsFunc(value, func(r rune) bool { return r == ';' || r == '\n' || r == '\r' }) {
		fragment = strings.TrimSpace(fragment)
		if len(fragment) >= len("cookie:") && strings.EqualFold(fragment[:len("cookie:")], "cookie:") {
			fragment = strings.TrimSpace(fragment[len("cookie:"):])
		}
		fragment = strings.Trim(fragment, "'\"")
		if key, found := strings.CutPrefix(fragment, name+"="); found {
			return strings.Trim(strings.TrimSpace(key), "'\"")
		}
	}
	if !strings.ContainsAny(value, " ;\r\n") && !strings.Contains(value, "=") {
		return strings.Trim(value, "'\"")
	}
	return ""
}

// LoadCredentials loads AUTH_TOKEN and USER_ID from environment variables and the credentials file.
func LoadCredentials(path string) (string, string, error) {
	values := map[string]string{}
	if path != "" {
		file, err := os.Open(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return "", "", fmt.Errorf("read credentials file: %w", err)
			}
		} else {
			defer func() { _ = file.Close() }()
			scanner := bufio.NewScanner(file)
			scanner.Buffer(make([]byte, 4096), credentialScannerMaxBytes)
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
					continue
				}
				parts := strings.SplitN(line, "=", 2)
				values[strings.TrimSpace(parts[0])] = strings.Trim(strings.TrimSpace(parts[1]), "\"'")
			}
			if err := scanner.Err(); err != nil {
				return "", "", fmt.Errorf("read credentials file: %w", err)
			}
		}
	}

	token := os.Getenv("AUTH_TOKEN")
	if token == "" {
		token = values["AUTH_TOKEN"]
	}
	userID := os.Getenv("USER_ID")
	if userID == "" {
		userID = values["USER_ID"]
	}
	if token == "" {
		return "", "", errors.New("GoPro is not connected; run gopro-yank login")
	}
	return token, userID, nil
}

// SaveCredentials writes AUTH_TOKEN and USER_ID atomically with mode 0600.
func SaveCredentials(path, token, userID string) error {
	if strings.ContainsAny(token, "\r\n") || strings.ContainsAny(userID, "\r\n") {
		return errors.New("credentials cannot contain newline characters")
	}
	if strings.TrimSpace(token) == "" {
		return errors.New("access token cannot be empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := file.Name()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	payload := []byte("AUTH_TOKEN=" + token + "\nUSER_ID=" + userID + "\n")
	if _, err = file.Write(payload); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
