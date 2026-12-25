// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

var (
	// Role-binding command flags.
	iamRoleBindingRole   string
	iamRoleBindingTenant string
)

// newIAMUserRoleBindingCommand creates the user role-binding command group.
func newIAMUserRoleBindingCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "role-binding",
		Short: "User role binding management",
		Long: `List, add and remove a user's tenant-scoped role bindings.

A binding grants the user a role within a tenant. A binding without
--binding-tenant is scoped to the user's own tenant (--tenant).`,
	}

	cmd.AddCommand(newIAMUserRoleBindingListCommand())
	cmd.AddCommand(newIAMUserRoleBindingAddCommand())
	cmd.AddCommand(newIAMUserRoleBindingRemoveCommand())

	return cmd
}

func newIAMUserRoleBindingListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list <user-id>",
		Short: "List a user's role bindings",
		Long: `List a user's tenant-scoped role bindings.

Examples:
  quicbaas iam user role-binding list 42 --tenant acme-corp
  quicbaas iam user role-binding list 42 --tenant acme-corp --output json`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserRoleBindingListCommand,
	}
}

func newIAMUserRoleBindingAddCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <user-id>",
		Short: "Add a role binding to a user",
		Long: `Bind a user to a role within a tenant.

Examples:
  quicbaas iam user role-binding add 42 --tenant acme-corp --role auditor
  quicbaas iam user role-binding add 42 --tenant acme-corp --role auditor --binding-tenant acme-corp`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserRoleBindingAddCommand,
	}
	addIAMRoleBindingFlags(cmd)
	return cmd
}

func newIAMUserRoleBindingRemoveCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove <user-id>",
		Short: "Remove a role binding from a user",
		Long: `Remove a user's binding to a role within a tenant.

Examples:
  quicbaas iam user role-binding remove 42 --tenant acme-corp --role auditor`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserRoleBindingRemoveCommand,
	}
	addIAMRoleBindingFlags(cmd)
	return cmd
}

func addIAMRoleBindingFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&iamRoleBindingRole, "role", "", "Role ID to bind (required)")
	cmd.Flags().StringVar(&iamRoleBindingTenant, "binding-tenant", "", "Tenant the binding is scoped to (default: the user's tenant)")
	_ = cmd.MarkFlagRequired("role")
}

func runIAMUserRoleBindingListCommand(cmd *cobra.Command, args []string) error {
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.role_binding.list", "--tenant flag is required")
	}

	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	bindings, err := iamClient.UserRoleBindings().List(ctx, globalTenantID, args[0])
	if err != nil {
		return formatError(err)
	}
	if bindings == nil {
		bindings = []iam.RoleBinding{}
	}

	format, err := cli.ParseOutputFormat(iamOutputFormat)
	if err != nil {
		return err
	}

	if format == cli.OutputFormatJSON {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(bindings)
	}

	if len(bindings) == 0 {
		fmt.Println("No role bindings")
		return nil
	}
	for _, b := range bindings {
		fmt.Printf("%s\t%s\n", b.RoleID, b.TenantID)
	}
	return nil
}

func runIAMUserRoleBindingAddCommand(cmd *cobra.Command, args []string) error {
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.role_binding.add", "--tenant flag is required")
	}

	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	userID := args[0]
	binding := iam.RoleBinding{RoleID: iamRoleBindingRole, TenantID: iamRoleBindingTenant}
	if err := iamClient.UserRoleBindings().Add(ctx, globalTenantID, userID, binding); err != nil {
		return formatError(err)
	}

	fmt.Printf("Role binding '%s' added to user '%s'\n", iamRoleBindingRole, userID)
	return nil
}

func runIAMUserRoleBindingRemoveCommand(cmd *cobra.Command, args []string) error {
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.role_binding.remove", "--tenant flag is required")
	}

	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	userID := args[0]
	binding := iam.RoleBinding{RoleID: iamRoleBindingRole, TenantID: iamRoleBindingTenant}
	if err := iamClient.UserRoleBindings().Remove(ctx, globalTenantID, userID, binding); err != nil {
		return formatError(err)
	}

	fmt.Printf("Role binding '%s' removed from user '%s'\n", iamRoleBindingRole, userID)
	return nil
}
