// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	accountSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
)

// newAccountSetupCommand builds `account setup`, the first-login step that
// asks for the first credential of each provider account awaiting one.
func newAccountSetupCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Set the first credential of each provider account awaiting one",
		Long: `The first-login step. Lists the tenant's provider accounts that await their first credential (the default account a new tenant gets for each frontier provider) and asks for each one's credential in turn, on stderr.

Each answer is one line: a long-lived token, such as the output of claude setup-token, or a credential JSON document on one line. An empty answer skips the account and leaves it awaiting its credential. On a terminal the answer is not echoed. The credential goes to the tenant's secret store and no command shows it again.

Examples:
  quicbaas --tenant acme account setup
  printf '%s\n\n' "$TOKEN" | quicbaas --tenant acme account setup --output json`,
		Args: cobra.NoArgs,
		RunE: runAccountSetup,
	}
}

// listAwaitingCredentialAccounts walks every page of the tenant's accounts
// and returns those awaiting their first credential, sorted by ID.
func listAwaitingCredentialAccounts(ctx context.Context, client accountSDK.Client, tenantID string) ([]*accountSDK.AccountInfo, error) {
	accounts, _, err := fetchPages(&pageFlags{All: true}, func(params page.Params) ([]*accountSDK.AccountInfo, page.Envelope, error) {
		resp, err := client.List(ctx, &accountSDK.ListAccountsRequest{
			TenantID: tenantID,
			Params:   params,
		})
		if err != nil || resp == nil {
			return nil, page.Envelope{}, err
		}
		return resp.Accounts, resp.Envelope, nil
	})
	if err != nil {
		return nil, err
	}

	awaiting := make([]*accountSDK.AccountInfo, 0, len(accounts))
	for _, account := range accounts {
		if account != nil && account.Status == accountSDK.StatusAwaitingCredential {
			awaiting = append(awaiting, account)
		}
	}
	sort.Slice(awaiting, func(i, j int) bool { return awaiting[i].ID < awaiting[j].ID })
	return awaiting, nil
}

// newAccountSetupAnswers returns a reader of one answer per call. On a
// terminal the answer is read without echo; otherwise it is one line of
// stdin, and a closed stdin answers empty, so every remaining account is
// skipped.
func newAccountSetupAnswers(cmd *cobra.Command) func() (string, error) {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && isTerminal(f) {
		return func() (string, error) {
			fd := f.Fd()
			if fd > math.MaxInt {
				// A closed *os.File reports ^uintptr(0); no terminal has that descriptor.
				return "", errors.New("account setup: stdin is closed")
			}
			answer, err := term.ReadPassword(int(fd))
			fmt.Fprintln(cmd.ErrOrStderr())
			if err != nil {
				return "", err
			}
			return strings.TrimSpace(string(answer)), nil
		}
	}

	reader := bufio.NewReader(in)
	return func() (string, error) {
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimSpace(line), nil
	}
}

// parseAccountSetupAnswer turns a non-empty answer into a credential: a
// credential JSON document when it starts with '{', otherwise a token.
func parseAccountSetupAnswer(answer string) (*accountSDK.Credential, error) {
	if strings.HasPrefix(answer, "{") {
		var credential accountSDK.Credential
		if err := json.Unmarshal([]byte(answer), &credential); err != nil {
			return nil, &AccountCredentialParseError{Source: "stdin", Err: err}
		}
		return &credential, nil
	}
	return &accountSDK.Credential{AccessToken: answer}, nil
}

// accountSetupSummary is the table output of account setup: one line per
// configured account, then one per skipped account.
func accountSetupSummary(configured, skipped []string) string {
	if len(configured) == 0 && len(skipped) == 0 {
		return "No provider account awaits a credential\n"
	}
	var b strings.Builder
	for _, id := range configured {
		fmt.Fprintf(&b, "Account %s credential set\n", id)
	}
	for _, id := range skipped {
		fmt.Fprintf(&b, "Account %s skipped: still awaiting its credential\n", id)
	}
	return b.String()
}

// runAccountSetup asks for the credential of each account awaiting one, in
// ID order, and sets each answered credential through the rotate verb. It
// stops at the first error and never prints an answer.
func runAccountSetup(cmd *cobra.Command, args []string) error {
	client, err := accountClientFactory()
	if err != nil {
		return formatError(err)
	}

	listCtx, cancelList := context.WithTimeout(context.Background(), globalTimeout)
	accounts, err := listAwaitingCredentialAccounts(listCtx, client, globalTenantID)
	cancelList()
	if err != nil {
		return formatError(err)
	}

	readAnswer := newAccountSetupAnswers(cmd)
	configured, skipped := []string{}, []string{}
	for _, account := range accounts {
		fmt.Fprintf(cmd.ErrOrStderr(), "Credential for %s (%s); an empty answer skips: ", account.ID, account.Provider)
		answer, err := readAnswer()
		if err != nil {
			return formatError(&AccountCredentialReadError{Source: "stdin", Err: err})
		}
		if answer == "" {
			skipped = append(skipped, account.ID)
			continue
		}

		credential, err := parseAccountSetupAnswer(answer)
		if err != nil {
			return formatError(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
		_, err = client.RotateCredential(ctx, &accountSDK.RotateCredentialRequest{
			TenantID:   globalTenantID,
			AccountID:  account.ID,
			Credential: credential,
		})
		cancel()
		if err != nil {
			return formatError(err)
		}
		configured = append(configured, account.ID)
	}

	return formatAccountAck(map[string]interface{}{"configured": configured, "skipped": skipped},
		accountSetupSummary(configured, skipped), accountOutputFmt, cmd.OutOrStdout())
}

// loginAwaitingAccounts lists, with the bearer a login has just issued, the
// tenant's provider accounts awaiting their first credential. It builds its
// own client: the shared SDK client may already exist without that bearer. A
// variable so tests replace the network call.
var loginAwaitingAccounts = func(ctx context.Context, tenantID, bearer string) ([]*accountSDK.AccountInfo, error) {
	opts, err := buildSDKClientOptionsWithToken(bearer)
	if err != nil {
		return nil, err
	}
	if address == "" {
		return nil, ErrEmptyAddress
	}
	client, err := quicbaas.NewClient(address, opts...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()
	return listAwaitingCredentialAccounts(ctx, client.Account(), tenantID)
}

// loginAccountSetupHintTimeout bounds the hint's account listing when no
// --timeout is set, so a slow server never holds a finished login.
const loginAccountSetupHintTimeout = 10 * time.Second

// writeLoginAccountSetupHint is the first-login pointer of `auth login`: when
// the tenant has provider accounts awaiting their first credential, it names
// them and the command that sets them. The login has already succeeded, so
// a failed listing prints nothing and is not an error.
func writeLoginAccountSetupHint(out io.Writer, tenantID, bearer string) {
	if tenantID == "" {
		return
	}
	timeout := globalTimeout
	if timeout <= 0 {
		timeout = loginAccountSetupHintTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	accounts, err := loginAwaitingAccounts(ctx, tenantID, bearer)
	if err != nil || len(accounts) == 0 {
		return
	}
	ids := make([]string, 0, len(accounts))
	for _, account := range accounts {
		ids = append(ids, account.ID)
	}
	fmt.Fprintf(out, "Provider accounts awaiting their first credential: %s\nSet them with: quicbaas --tenant %s account setup\n",
		strings.Join(ids, ", "), tenantID)
}
