package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/airboxhq/airbox-go"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type config struct {
	APIKey     string `json:"api_key,omitempty"`
	AccountKey string `json:"account_key,omitempty"`
}

// configPath is airbox/config.json in XDG_CONFIG_HOME, ~/.config or, on Windows, %AppData%.
func configPath() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" && runtime.GOOS == "windows" {
		return userConfigPath()
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}

	return filepath.Join(dir, "airbox", "config.json"), nil
}

func userConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, "airbox", "config.json"), nil
}

func loadConfig() config {
	var saved config
	path, err := configPath()
	if err != nil {
		return saved
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(raw, &saved)
	}

	return saved
}

func saveConfig(saved config) (string, error) {
	path, err := configPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	raw, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return "", err
	}

	return path, os.WriteFile(path, append(raw, '\n'), 0o600)
}

// mode is "test" or "live" from the key's prefix, empty when it is not an Airbox key.
func mode(key string) string {
	switch {
	case strings.HasPrefix(key, "abx_test_"):
		return "test"
	case strings.HasPrefix(key, "abx_live_"):
		return "live"
	}

	return ""
}

func (a *app) loginCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Save an API key or an account key for the next commands",
		Long: `Saves a key in ~/.config/airbox/config.json, readable by you only. A workspace key
(abx_test_ or abx_live_) and an account key (abx_acct_) are saved side by side,
one of each: logging in with one leaves the other.

Paste it at the prompt, or pipe it in: printenv AIRBOX_API_KEY | airbox login
The key is checked with the API before it is saved. An account key is made on
` + settingsPage + `.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			key, err := a.readKey()
			if err != nil {
				return err
			}
			if isAccountKey(key) {
				return a.loginAccount(cmd, key)
			}
			if mode(key) == "" {
				return errors.New("that is not an Airbox key: it starts with abx_test_ or abx_live_, or abx_acct_ for an account key")
			}

			client := airbox.NewClient(key, airbox.WithHTTPClient(a.http()))
			if _, err := client.Channels.List(a.context(cmd)); err != nil {
				return err
			}

			saved := loadConfig()
			saved.APIKey = key
			path, err := saveConfig(saved)
			if err != nil {
				return err
			}
			if a.json() {
				return a.print(map[string]string{"mode": mode(key), "path": path})
			}
			fmt.Fprintf(a.stderr, "Saved your %s key to %s\n", mode(key), path)

			return nil
		},
	}
}

// loginAccount checks an account key with GET /account and saves it next to the workspace key.
func (a *app) loginAccount(cmd *cobra.Command, key string) error {
	if _, err := a.call(a.context(cmd), http.MethodGet, baseURL()+"/account", key, nil, nil); err != nil {
		return err
	}
	saved := loadConfig()
	saved.AccountKey = key
	path, err := saveConfig(saved)
	if err != nil {
		return err
	}
	if a.json() {
		return a.print(map[string]string{"mode": "account", "path": path})
	}
	fmt.Fprintf(a.stderr, "Saved your account key to %s\n", path)

	return nil
}

// readKey asks for the key without echoing it in a terminal, and reads standard input otherwise.
func (a *app) readKey() (string, error) {
	if file, ok := a.stdin.(*os.File); ok && isTerminal(file) {
		fmt.Fprint(a.stderr, "Paste your API key: ")
		raw, err := term.ReadPassword(int(file.Fd()))
		fmt.Fprintln(a.stderr)
		return strings.TrimSpace(string(raw)), err
	}

	raw, err := io.ReadAll(io.LimitReader(a.stdin, 4096))

	return strings.TrimSpace(string(raw)), err
}

func (a *app) logoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove the saved keys",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			path, err := configPath()
			if err != nil {
				return err
			}
			err = os.Remove(path)
			if errors.Is(err, os.ErrNotExist) {
				a.note("No key was saved.")
				return nil
			}
			if err == nil {
				a.note("Removed the keys saved in %s", path)
			}

			return err
		},
	}
}
