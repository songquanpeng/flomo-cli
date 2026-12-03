package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/songquanpeng/flomo-cli/internal/auth"
	"github.com/songquanpeng/flomo-cli/internal/flomo"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newLoginCommand(rt *runtime) *cobra.Command {
	var account string
	var passwordStdin, wechat, noOpen bool
	cmd := &cobra.Command{
		Use:   "login [account]",
		Short: "Log in with a WeChat QR code or a flomo account",
		Args:  cobra.MaximumNArgs(1),
		Example: `  flomo login
  flomo login --wechat --no-open
  flomo login --account you@example.com
  printf '%s' "$FLOMO_PASSWORD" | flomo login --account you@example.com --password-stdin`,
		RunE: func(cmd *cobra.Command, args []string) error {
			accountSpecified := cmd.Flags().Changed("account") || len(args) == 1
			if account == "" && len(args) == 1 {
				account = args[0]
			}
			account = strings.TrimSpace(account)
			if wechat && (accountSpecified || passwordStdin) || noOpen && accountSpecified {
				return errors.New("choose WeChat QR login or account/password login")
			}
			if account == "" && (accountSpecified || passwordStdin) {
				return errors.New("account is required for password login; pass --account or a positional account")
			}
			authStore, cfg, err := rt.authStore()
			if err != nil {
				return err
			}
			ctx := commandContext(cmd)
			credentials := auth.Credentials{DeviceID: uuid.NewString(), Account: account}
			client := flomo.NewClient(cfg.APIBase, "", credentials.DeviceID)
			var nickname string
			if account == "" {
				session, err := rt.loginWithWeChat(ctx, client, noOpen)
				if err != nil {
					return err
				}
				credentials.AccessToken = session.AccessToken
				credentials.RefreshToken = session.RefreshToken
				credentials.AccessExpiresAt = session.AccessExpiresAt
				credentials.APIBase = strings.TrimRight(cfg.APIBase, "/")
				profile, err := flomo.NewClient(cfg.APIBase, session.AccessToken, credentials.DeviceID).Me(ctx)
				if err != nil {
					return fmt.Errorf("verify WeChat login: %w", err)
				}
				credentials.Account = profile.Email
				if credentials.Account == "" {
					credentials.Account = profile.Slug
				}
				nickname = profile.Nickname
			} else {
				password, err := readPassword(rt, passwordStdin)
				if err != nil {
					return err
				}
				result, err := client.Login(ctx, account, password)
				if err != nil {
					return fmt.Errorf("login failed: %w", err)
				}
				credentials.AccessToken = result.AccessToken
				nickname = result.Nickname
			}
			if err := authStore.Save(ctx, credentials); err != nil {
				return err
			}
			output := map[string]any{
				"logged_in":          true,
				"account":            credentials.Account,
				"nickname":           nickname,
				"suggested_commands": []string{"flomo sync --json"},
			}
			if rt.wantsJSON() {
				return writeJSON(rt.out, output, true)
			}
			name := credentials.Account
			if name == "" {
				name = nickname
			}
			if name != "" {
				fmt.Fprintf(rt.out, "Logged in as %s. ", name)
			} else {
				fmt.Fprint(rt.out, "Logged in. ")
			}
			fmt.Fprintln(rt.out, "Run `flomo sync` to build the local index.")
			return nil
		},
	}
	cmd.Flags().StringVarP(&account, "account", "a", "", "flomo email address or phone number")
	cmd.Flags().BoolVar(&passwordStdin, "password-stdin", false, "read password from standard input (recommended for agents/CI)")
	cmd.Flags().BoolVar(&wechat, "wechat", false, "log in with a WeChat QR code (default)")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "only print the QR image path")
	return cmd
}

func sessionClient(apiBase string, store *auth.Store, initial auth.Credentials) (*flomo.Client, error) {
	base := strings.TrimRight(apiBase, "/")
	if initial.APIBase != "" && initial.APIBase != base {
		return nil, errors.New("saved flomo session belongs to a different API base; run `flomo login` for this server")
	}
	if initial.RefreshToken == "" {
		return flomo.NewClient(base, initial.AccessToken, initial.DeviceID), nil
	}
	refresher := flomo.NewClient(base, "", initial.DeviceID)
	source := func(ctx context.Context) (string, error) {
		current, err := store.Load()
		if err != nil {
			return "", err
		}
		if current.DeviceID != initial.DeviceID || current.APIBase != base {
			return "", errors.New("flomo session changed; run the command again")
		}
		if current.AccessExpiresAt > time.Now().Add(30*time.Second).Unix() {
			return current.AccessToken, nil
		}
		updated, err := store.Update(ctx, func(current auth.Credentials) (auth.Credentials, error) {
			if current.DeviceID != initial.DeviceID || current.APIBase != base {
				return current, errors.New("flomo session changed; run the command again")
			}
			if current.AccessExpiresAt > time.Now().Add(30*time.Second).Unix() {
				return current, nil
			}
			session, err := refresher.RefreshSession(ctx, current.RefreshToken)
			if err != nil {
				return current, err
			}
			current.AccessToken = session.AccessToken
			current.RefreshToken = session.RefreshToken
			current.AccessExpiresAt = session.AccessExpiresAt
			return current, nil
		})
		return updated.AccessToken, err
	}
	return flomo.NewClient(base, "", initial.DeviceID, flomo.WithTokenSource(source)), nil
}

func readPassword(rt *runtime, fromStdin bool) (string, error) {
	if fromStdin {
		password, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
		if err != nil {
			return "", fmt.Errorf("read password: %w", err)
		}
		value := strings.TrimRight(string(password), "\r\n")
		if value == "" {
			return "", errors.New("password from stdin is empty")
		}
		return value, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", errors.New("stdin is not a terminal; use --password-stdin")
	}
	fmt.Fprint(rt.errOut, "Password: ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(rt.errOut)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	if len(password) == 0 {
		return "", errors.New("password is empty")
	}
	return string(password), nil
}

func newLogoutCommand(rt *runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove the saved access token (local memos are kept)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			authStore, _, err := rt.authStore()
			if err != nil {
				return err
			}
			if err := authStore.Delete(commandContext(cmd)); err != nil {
				return err
			}
			if rt.wantsJSON() {
				return writeJSON(rt.out, map[string]bool{"logged_in": false}, true)
			}
			fmt.Fprintln(rt.out, "Logged out. The local memo database was kept.")
			return nil
		},
	}
}

func newStatusCommand(rt *runtime) *cobra.Command {
	var offline bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show login, sync, and local database status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			store, cfg, err := rt.openStore()
			if err != nil {
				return err
			}
			defer store.Close()
			stats, err := store.Stats(commandContext(cmd))
			if err != nil {
				return err
			}
			authStore := auth.NewStore(cfg.AuthPath())
			credentials, authErr := authStore.Load()
			result := map[string]any{
				"logged_in":      authErr == nil,
				"account":        credentials.Account,
				"database":       cfg.DBPath,
				"local_memos":    stats.Memos,
				"local_deleted":  stats.Deleted,
				"last_synced_at": stats.LastSynced,
			}
			suggestedCommands := []string{}
			if authErr != nil {
				suggestedCommands = append(suggestedCommands, "flomo login")
			} else if stats.Memos == 0 {
				suggestedCommands = append(suggestedCommands, "flomo sync --json")
			} else {
				suggestedCommands = append(suggestedCommands, "flomo list --json", "flomo search '<topic>' --json")
			}
			result["suggested_commands"] = suggestedCommands
			if authErr == nil && !offline {
				client, err := sessionClient(cfg.APIBase, authStore, credentials)
				if err != nil {
					return err
				}
				me, err := client.Me(commandContext(cmd))
				if err != nil {
					return fmt.Errorf("verify login: %w", err)
				}
				result["remote_user"] = me
			}
			if rt.wantsJSON() {
				return writeJSON(rt.out, result, true)
			}
			fmt.Fprintf(rt.out, "Logged in: %v\nLocal memos: %d\nLast sync: %s\nDatabase: %s\n", result["logged_in"], stats.Memos, emptyDash(stats.LastSynced), cfg.DBPath)
			if len(suggestedCommands) > 0 {
				fmt.Fprintf(rt.out, "Next: %s\n", suggestedCommands[0])
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "do not contact flomo to verify the token")
	return cmd
}

func emptyDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func newCompletionCommand(root *cobra.Command) *cobra.Command {
	cmd := &cobra.Command{
		Use:       "completion [bash|zsh|fish|powershell]",
		Short:     "Generate shell completion code",
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "bash":
				return root.GenBashCompletion(cmd.OutOrStdout())
			case "zsh":
				return root.GenZshCompletion(cmd.OutOrStdout())
			case "fish":
				return root.GenFishCompletion(cmd.OutOrStdout(), true)
			case "powershell":
				return root.GenPowerShellCompletion(cmd.OutOrStdout())
			default:
				return errors.New("unsupported shell")
			}
		},
	}
	cmd.SetOut(root.OutOrStdout())
	return cmd
}
