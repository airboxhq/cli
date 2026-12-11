package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/airboxhq/airbox-go"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type config struct {
	APIKey string `json:"api_key"`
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
		Short: "Save an API key for the next commands",
		Long: `Saves an API key in ~/.config/airbox/config.json, readable by you only.

Paste it at the prompt, or pipe it in: printenv AIRBOX_API_KEY | airbox login
The key is checked with the API before it is saved.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			key, err := a.readKey()
			if err != nil {
				return err
			}
			if mode(key) == "" {
				return errors.New("that is not an Airbox API key: it starts with abx_test_ or abx_live_")
			}

			client := airbox.NewClient(key, airbox.WithHTTPClient(a.http()))
			if _, err := client.Channels.List(a.context(cmd)); err != nil {
				return err
			}

			path, err := saveConfig(config{APIKey: key})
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
		Short: "Remove the saved API key",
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
				a.note("Removed the key saved in %s", path)
			}

			return err
		},
	}
}
