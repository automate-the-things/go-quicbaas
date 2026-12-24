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

// Package main provides IAM user management CLI commands for QuicBaaS.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

var (
	// User command flags.
	iamUserName         string
	iamUserRoles        []string
	iamUserRole         string
	iamUserRejectReason string
)

// newIAMUserCommand creates the user command group.
func newIAMUserCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "User management commands",
		Long: `Manage users within a tenant.

Users are the primary identity entities in the IAM system. Each user
belongs to a tenant and can be assigned roles.

All user commands require the --tenant flag to specify the tenant context.`,
	}

	// Add subcommands
	cmd.AddCommand(newIAMUserCreateCommand())
	cmd.AddCommand(newIAMUserGetCommand())
	cmd.AddCommand(newIAMUserUpdateCommand())
	cmd.AddCommand(newIAMUserDeleteCommand())
	cmd.AddCommand(newIAMUserListCommand())
	cmd.AddCommand(newIAMUserRoleCommand())
	cmd.AddCommand(newIAMUserRoleBindingCommand())
	cmd.AddCommand(newIAMUserApproveCommand())
	cmd.AddCommand(newIAMUserRejectCommand())
	cmd.AddCommand(newIAMUserSuspendCommand())
	cmd.AddCommand(newIAMUserUnsuspendCommand())

	return cmd
}

// newIAMUserRoleCommand creates the user role subcommand group.
func newIAMUserRoleCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "role",
		Short: "User role management",
		Long:  `Manage role assignments for users within a tenant.`,
	}

	cmd.AddCommand(newIAMUserRoleAssignCommand())
	cmd.AddCommand(newIAMUserRoleRevokeCommand())

	return cmd
}

// newIAMUserRoleAssignCommand creates the user role assign command.
func newIAMUserRoleAssignCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "assign",
		Short: "Assign a role to a user",
		Long: `Assign a role to a user within a tenant.

Examples:
  quicbaas iam user role assign --tenant acme-corp --user user@example.com --role admin`,
		RunE: runIAMUserRoleAssignCommand,
	}

	cmd.Flags().StringVar(&iamUserRole, "role", "", "Role to assign (required)")
	cmd.Flags().StringVar(&iamRoleUserID, "user", "", "User ID or email (required)")
	cmd.MarkFlagRequired("role")
	cmd.MarkFlagRequired("user")

	return cmd
}

// runIAMUserRoleAssignCommand executes the user role assign command.
func runIAMUserRoleAssignCommand(cmd *cobra.Command, args []string) error {
	// Validate required flags
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.role.assign", "--tenant flag is required")
	}

	// Create IAM client
	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Assign role using SDK sub-client
	log.Infof("Assigning role %s to user %s in tenant: %s", iamUserRole, iamRoleUserID, globalTenantID)
	if err := iamClient.User().AssignRole(ctx, globalTenantID, iamRoleUserID, iamUserRole); err != nil {
		return formatError(err)
	}

	fmt.Printf("Role '%s' assigned to user '%s' successfully\n", iamUserRole, iamRoleUserID)
	return nil
}

// newIAMUserRoleRevokeCommand creates the user role revoke command.
func newIAMUserRoleRevokeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "revoke",
		Short: "Revoke a role from a user",
		Long: `Revoke a role from a user within a tenant.

Examples:
  quicbaas iam user role revoke --tenant acme-corp --user user@example.com --role admin`,
		RunE: runIAMUserRoleRevokeCommand,
	}

	cmd.Flags().StringVar(&iamUserRole, "role", "", "Role to revoke (required)")
	cmd.Flags().StringVar(&iamRoleUserID, "user", "", "User ID or email (required)")
	cmd.MarkFlagRequired("role")
	cmd.MarkFlagRequired("user")

	return cmd
}

// runIAMUserRoleRevokeCommand executes the user role revoke command.
func runIAMUserRoleRevokeCommand(cmd *cobra.Command, args []string) error {
	// Validate required flags
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.role.revoke", "--tenant flag is required")
	}

	// Create IAM client
	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Revoke role using SDK sub-client
	log.Infof("Revoking role %s from user %s in tenant: %s", iamUserRole, iamRoleUserID, globalTenantID)
	if err := iamClient.User().RevokeRole(ctx, globalTenantID, iamRoleUserID, iamUserRole); err != nil {
		return formatError(err)
	}

	fmt.Printf("Role '%s' revoked from user '%s' successfully\n", iamUserRole, iamRoleUserID)
	return nil
}

// newIAMUserCreateCommand creates the user create command.
func newIAMUserCreateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create <email>",
		Short: "Create a new user",
		Long: `Create a new user within a tenant.

The email address serves as the unique identifier for the user within the tenant.
QuicBaaS is passwordless — the new user is created in the pending state and
must complete invite-based activation (FIDO2 / PIV) before they can sign in.
You can optionally assign roles during creation.

Examples:
  # Create basic user
  quicbaas iam user create alice@acme.com --tenant acme-corp --name "Alice Smith"

  # Create user with roles
  quicbaas iam user create alice@acme.com --tenant acme-corp --name "Alice" --roles admin,developer`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserCreateCommand,
	}

	cmd.Flags().StringVar(&iamUserName, "name", "", "User display name (required)")
	cmd.Flags().StringSliceVar(&iamUserRoles, "roles", []string{}, "Roles to assign (comma-separated)")
	cmd.Flags().StringVar(&iamUserRole, "role", "", "Single role to assign (alternative to --roles)")
	cmd.MarkFlagRequired("name")

	return cmd
}

// runIAMUserCreateCommand executes the user create command.
func runIAMUserCreateCommand(cmd *cobra.Command, args []string) error {
	email := args[0]

	// Validate required flags
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.create", "--tenant flag is required")
	}

	// Merge --role into --roles if provided
	roles := iamUserRoles
	if iamUserRole != "" {
		roles = append(roles, iamUserRole)
	}

	// Create IAM client
	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Create user using SDK sub-client
	log.Debugf("Creating user: %s in tenant: %s", email, globalTenantID)
	// QuicBaaS is passwordless — auth is FIDO2 / PIV via the invite flow.
	// CreateUser puts the user in `pending` state; the operator shares the
	// returned invite URL out-of-band so the user can register their hardware
	// authenticator.
	user, err := iamClient.User().Create(ctx, globalTenantID, &iam.CreateUserRequest{
		Username:    email,
		Email:       email,
		DisplayName: iamUserName,
		Roles:       roles,
	})
	if err != nil {
		return formatError(err)
	}

	// Format output
	format, err := cli.ParseOutputFormat(iamOutputFormat)
	if err != nil {
		return err
	}

	switch format {
	case cli.OutputFormatJSON:
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(user)

	default:
		writeCreatedUser(os.Stdout, user)
	}

	return nil
}

// writeCreatedUser prints a created user, and the activation invite of a
// pending one: the server returns the token on this call only.
func writeCreatedUser(w io.Writer, user *iam.User) {
	fmt.Fprintln(w, "User created successfully:")
	fmt.Fprintf(w, "  ID: %s\n", user.ID)
	fmt.Fprintf(w, "  Email: %s\n", user.Email)
	fmt.Fprintf(w, "  Name: %s\n", user.DisplayName)
	fmt.Fprintf(w, "  Tenant: %s\n", user.TenantID)
	if len(user.Roles) > 0 {
		fmt.Fprintf(w, "  Roles: %s\n", strings.Join(user.Roles, ", "))
	}
	fmt.Fprintf(w, "  Created: %s\n", user.CreatedAt.Format("2006-01-02 15:04:05"))
	if user.InviteToken == "" {
		return
	}
	fmt.Fprintln(w, "Activation invite (shown once; share it with the user out-of-band):")
	if user.InviteURL != "" {
		fmt.Fprintf(w, "  URL: %s\n", user.InviteURL)
	}
	fmt.Fprintf(w, "  Token: %s\n", user.InviteToken)
	if user.InviteExpiresAt != nil {
		fmt.Fprintf(w, "  Expires: %s\n", user.InviteExpiresAt.Format("2006-01-02 15:04:05 MST"))
	}
}

// newIAMUserGetCommand creates the user get command.
func newIAMUserGetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <user-id>",
		Short: "Get user details",
		Long: `Retrieve detailed information about a specific user.

Examples:
  # Get user details
  quicbaas iam user get user_abc123 --tenant acme-corp

  # Get user as JSON
  quicbaas iam user get user_abc123 --tenant acme-corp --output json`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserGetCommand,
	}

	return cmd
}

// runIAMUserGetCommand executes the user get command.
func runIAMUserGetCommand(cmd *cobra.Command, args []string) error {
	userID := args[0]

	// Validate required flags
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.get", "--tenant flag is required")
	}

	// Create IAM client
	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Get user using SDK sub-client
	log.Debugf("Getting user: %s in tenant: %s", userID, globalTenantID)
	user, err := iamClient.User().Get(ctx, globalTenantID, userID)
	if err != nil {
		return formatError(err)
	}

	// Format output
	format, err := cli.ParseOutputFormat(iamOutputFormat)
	if err != nil {
		return err
	}

	switch format {
	case cli.OutputFormatJSON:
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(user)

	default:
		fmt.Println("User Details:")
		fmt.Printf("  ID: %s\n", user.ID)
		fmt.Printf("  Email: %s\n", user.Email)
		fmt.Printf("  Name: %s\n", user.DisplayName)
		fmt.Printf("  Tenant: %s\n", user.TenantID)
		fmt.Printf("  Roles: %s\n", strings.Join(user.Roles, ", "))
		fmt.Printf("  Created: %s\n", user.CreatedAt.Format("2006-01-02 15:04:05"))
		fmt.Printf("  Updated: %s\n", user.UpdatedAt.Format("2006-01-02 15:04:05"))
	}

	return nil
}

// newIAMUserUpdateCommand creates the user update command.
func newIAMUserUpdateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update <user-id>",
		Short: "Update user information",
		Long: `Update an existing user's information.

At least one flag must be specified to update the user.
--roles replaces the user's roles; roles not listed are revoked.

Examples:
  # Update user name
  quicbaas iam user update user_abc123 --tenant acme-corp --name "Alice Johnson"

  # Update user roles
  quicbaas iam user update user_abc123 --tenant acme-corp --roles admin,developer`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserUpdateCommand,
	}

	cmd.Flags().StringVar(&iamUserName, "name", "", "New user name")
	cmd.Flags().StringSliceVar(&iamUserRoles, "roles", nil, "New roles for user (comma-separated)")

	return cmd
}

// runIAMUserUpdateCommand executes the user update command.
func runIAMUserUpdateCommand(cmd *cobra.Command, args []string) error {
	userID := args[0]

	// Validate required flags
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.update", "--tenant flag is required")
	}

	// Check if at least one update flag is provided
	if !cmd.Flags().Changed("name") && !cmd.Flags().Changed("roles") {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.update", "at least one of --name or --roles must be specified")
	}

	nameChanged, rolesChanged := cmd.Flags().Changed("name"), cmd.Flags().Changed("roles")
	var wantedRoles []string
	if rolesChanged {
		var err error
		if wantedRoles, err = parseUserUpdateRoles(iamUserRoles); err != nil {
			return err
		}
	}

	// Create IAM client
	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Update user using SDK sub-client
	log.Debugf("Updating user: %s in tenant: %s", userID, globalTenantID)
	var user *iam.User
	if nameChanged {
		user, err = iamClient.User().Update(ctx, globalTenantID, userID, &iam.UpdateUserRequest{DisplayName: iamUserName})
		if err != nil {
			return formatError(err)
		}
	}
	if rolesChanged {
		user, err = replaceUserRoles(ctx, iamClient, userID, wantedRoles)
		if err != nil {
			if nameChanged {
				err = fmt.Errorf("the name was changed, but the role update failed: %w", err)
			}
			return formatError(err)
		}
	}

	fmt.Println("User updated successfully:")
	fmt.Printf("  ID: %s\n", user.ID)
	fmt.Printf("  Email: %s\n", user.Email)
	fmt.Printf("  Name: %s\n", user.DisplayName)
	fmt.Printf("  Roles: %s\n", strings.Join(user.Roles, ", "))

	return nil
}

// parseUserUpdateRoles returns the roles of a --roles value, trimmed and
// without duplicates, in the order given. A blank entry or an empty list is
// refused, so the flag never removes every role.
func parseUserUpdateRoles(values []string) ([]string, error) {
	roles := make([]string, 0, len(values))
	for _, value := range values {
		role := strings.TrimSpace(value)
		if role == "" {
			roles = nil
			break
		}
		if !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	if len(roles) == 0 {
		return nil, errors.Newf(errors.ErrInvalidInput, "iam.user.update",
			"--roles needs at least one role and no blank entries; use 'quicbaas iam user role revoke' to remove roles")
	}
	return roles, nil
}

// replaceUserRoles makes wanted the full list of the user's roles and returns
// the user as the server then holds it. It assigns before it revokes, so a
// failure never leaves the user without roles.
func replaceUserRoles(ctx context.Context, iamClient iam.Client, userID string, wanted []string) (*iam.User, error) {
	users := iamClient.User()
	user, err := users.Get(ctx, globalTenantID, userID)
	if err != nil {
		return nil, err
	}

	for _, role := range wanted {
		if slices.Contains(user.Roles, role) {
			continue
		}
		if err := users.AssignRole(ctx, globalTenantID, userID, role); err != nil {
			return nil, fmt.Errorf("failed to assign role %q (earlier role changes stay in place): %w", role, err)
		}
	}
	for _, role := range user.Roles {
		if slices.Contains(wanted, role) {
			continue
		}
		if err := users.RevokeRole(ctx, globalTenantID, userID, role); err != nil {
			return nil, fmt.Errorf("failed to revoke role %q (earlier role changes stay in place): %w", role, err)
		}
	}

	user, err = users.Get(ctx, globalTenantID, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the user back after the role update: %w", err)
	}
	if !sameRoleSet(user.Roles, wanted) {
		return nil, errors.Newf(errors.ErrInternal, "iam.user.update",
			"the user's roles are [%s] after the update, not the requested [%s]",
			strings.Join(user.Roles, ", "), strings.Join(wanted, ", "))
	}
	return user, nil
}

// sameRoleSet reports whether a and b hold the same roles in any order.
func sameRoleSet(a, b []string) bool {
	missingFrom := func(roles []string) func(string) bool {
		return func(role string) bool { return !slices.Contains(roles, role) }
	}
	return !slices.ContainsFunc(a, missingFrom(b)) && !slices.ContainsFunc(b, missingFrom(a))
}

// newIAMUserDeleteCommand creates the user delete command.
func newIAMUserDeleteCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <user-id>",
		Short: "Delete a user",
		Long: `Delete a user from the tenant.

WARNING: This operation is irreversible and will revoke all user sessions.

Examples:
  # Delete user with confirmation
  quicbaas iam user delete user_abc123 --tenant acme-corp

  # Delete user without confirmation
  quicbaas iam user delete user_abc123 --tenant acme-corp --yes`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserDeleteCommand,
	}

	return cmd
}

// runIAMUserDeleteCommand executes the user delete command.
func runIAMUserDeleteCommand(cmd *cobra.Command, args []string) error {
	userID := args[0]

	// Validate required flags
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.delete", "--tenant flag is required")
	}

	// Confirmation prompt unless --yes is specified
	if !iamForce {
		fmt.Printf("Are you sure you want to delete user '%s'? This cannot be undone. (y/N): ", userID)
		var response string
		fmt.Scanln(&response)
		response = strings.TrimSpace(strings.ToLower(response))
		if response != "y" && response != "yes" {
			fmt.Println("Delete cancelled")
			return nil
		}
	}

	// Create IAM client
	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Delete user using SDK sub-client
	log.Debugf("Deleting user: %s from tenant: %s", userID, globalTenantID)
	if err := iamClient.User().Delete(ctx, globalTenantID, userID); err != nil {
		return formatError(err)
	}

	fmt.Printf("User '%s' deleted successfully\n", userID)
	return nil
}

// newIAMUserListCommand creates the user list command.
func newIAMUserListCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List users in a tenant",
		Long: `List all users within a tenant.

You can optionally filter users by role.

Examples:
  # List all users in tenant
  quicbaas iam user list --tenant acme-corp

  # List users with specific role
  quicbaas iam user list --tenant acme-corp --role admin

  # List users as JSON
  quicbaas iam user list --tenant acme-corp --output json`,
		RunE: runIAMUserListCommand,
	}

	cmd.Flags().StringVar(&iamUserRole, "role", "", "Filter by role")

	return cmd
}

// runIAMUserListCommand executes the user list command.
func runIAMUserListCommand(cmd *cobra.Command, args []string) error {
	// Validate required flags
	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.list", "--tenant flag is required")
	}

	// Create IAM client
	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// List users using SDK sub-client
	log.Debugf("Listing users in tenant: %s", globalTenantID)
	resp, err := iamClient.User().List(ctx, globalTenantID, &iam.ListUsersRequest{
		RoleID: iamUserRole,
	})
	if err != nil {
		return formatError(err)
	}

	users := resp.Users

	// Format output
	format, err := cli.ParseOutputFormat(iamOutputFormat)
	if err != nil {
		return err
	}

	switch format {
	case cli.OutputFormatJSON:
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(users)

	default:
		if len(users) == 0 {
			fmt.Println("No users found")
			return nil
		}

		fmt.Printf("%-25s %-35s %-30s %-20s %s\n", "ID", "EMAIL", "NAME", "ROLES", "CREATED")
		fmt.Println(strings.Repeat("-", 140))
		for _, user := range users {
			roles := strings.Join(user.Roles, ",")
			if len(roles) > 20 {
				roles = roles[:17] + "..."
			}
			fmt.Printf("%-25s %-35s %-30s %-20s %s\n",
				user.ID,
				user.Email,
				user.DisplayName,
				roles,
				user.CreatedAt.Format("2006-01-02 15:04"))
		}
		fmt.Printf("\nTotal: %d users\n", len(users))
	}

	return nil
}

// newIAMUserApproveCommand creates the user approve command.
func newIAMUserApproveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "approve <user-id>",
		Short: "Approve a pending self-registered user",
		Long: `Approve a self-registered user who is awaiting admin approval.

The user's state transitions from pending to active. They can then sign in
with their registered hardware authenticator.

Examples:
  quicbaas iam user approve user_abc123 --tenant acme-corp`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserApproveCommand,
	}
}

// runIAMUserApproveCommand executes the user approve command.
func runIAMUserApproveCommand(_ *cobra.Command, args []string) error {
	userID := args[0]

	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.approve", "--tenant flag is required")
	}

	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	log.Infof("Approving user %s in tenant %s", userID, globalTenantID)
	if err := iamClient.User().Approve(ctx, globalTenantID, userID); err != nil {
		return formatError(err)
	}

	fmt.Printf("User '%s' approved successfully\n", userID)
	return nil
}

// newIAMUserSuspendCommand creates the iam user suspend command.
func newIAMUserSuspendCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "suspend <user-id>",
		Short: "Suspend a user (not yet supported)",
		Long: `Suspend a user within a tenant.

User suspension is go-qrdb IAM state that no transport serves yet
(go-qrdb#801). Until it lands, the client refuses the request before any
transport call: this command reports that refusal
(UserSuspensionUnsupportedError), exits non-zero and changes nothing.

Examples:
  quicbaas iam user suspend user_abc123 --tenant acme-corp`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserSuspendCommand,
	}
}

// runIAMUserSuspendCommand executes the iam user suspend command.
func runIAMUserSuspendCommand(_ *cobra.Command, args []string) error {
	userID := args[0]

	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.suspend", "--tenant flag is required")
	}

	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	log.Infof("Suspending user %s in tenant %s", userID, globalTenantID)
	if err := iamClient.User().Suspend(ctx, globalTenantID, userID); err != nil {
		return formatError(err)
	}

	fmt.Printf("User '%s' suspended successfully\n", userID)
	return nil
}

// newIAMUserUnsuspendCommand creates the iam user unsuspend command.
func newIAMUserUnsuspendCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "unsuspend <user-id>",
		Short: "Unsuspend a user (not yet supported)",
		Long: `Lift a user's suspension within a tenant.

User suspension is go-qrdb IAM state that no transport serves yet
(go-qrdb#801). Until it lands, the client refuses the request before any
transport call: this command reports that refusal
(UserSuspensionUnsupportedError), exits non-zero and changes nothing.

Examples:
  quicbaas iam user unsuspend user_abc123 --tenant acme-corp`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserUnsuspendCommand,
	}
}

// runIAMUserUnsuspendCommand executes the iam user unsuspend command.
func runIAMUserUnsuspendCommand(_ *cobra.Command, args []string) error {
	userID := args[0]

	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.unsuspend", "--tenant flag is required")
	}

	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	log.Infof("Unsuspending user %s in tenant %s", userID, globalTenantID)
	if err := iamClient.User().Unsuspend(ctx, globalTenantID, userID); err != nil {
		return formatError(err)
	}

	fmt.Printf("User '%s' unsuspended successfully\n", userID)
	return nil
}

// newIAMUserRejectCommand creates the user reject command.
func newIAMUserRejectCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reject <user-id>",
		Short: "Reject a pending self-registered user",
		Long: `Reject a self-registered user who is awaiting admin approval.

The user's state transitions to disabled. The account is soft-deleted and
retained for the configured audit retention period.

Examples:
  quicbaas iam user reject user_abc123 --tenant acme-corp
  quicbaas iam user reject user_abc123 --tenant acme-corp --reason "Policy violation"`,
		Args: cobra.ExactArgs(1),
		RunE: runIAMUserRejectCommand,
	}

	cmd.Flags().StringVar(&iamUserRejectReason, "reason", "", "Optional rejection reason for audit log")
	return cmd
}

// runIAMUserRejectCommand executes the user reject command.
func runIAMUserRejectCommand(_ *cobra.Command, args []string) error {
	userID := args[0]

	if globalTenantID == "" {
		return errors.Newf(errors.ErrInvalidInput, "iam.user.reject", "--tenant flag is required")
	}

	iamClient, err := createIAMClient()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	log.Infof("Rejecting user %s in tenant %s", userID, globalTenantID)
	if err := iamClient.User().Reject(ctx, globalTenantID, userID, iamUserRejectReason); err != nil {
		return formatError(err)
	}

	fmt.Printf("User '%s' rejected successfully\n", userID)
	return nil
}
