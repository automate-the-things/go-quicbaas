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

package rest

import "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"

// userFromList returns the user that matches from the reply to a filtered user
// list. An empty list is a not found error. A list of other users only, or a
// reply without a list, is an internal error: a server that ignores the filter
// says nothing about whether the user exists.
func userFromList(resp interface{}, matches func(user map[string]interface{}) bool) (interface{}, error) {
	const op = "iamRESTHandler.userFromList"
	reply, ok := resp.(map[string]interface{})
	if !ok {
		return nil, errors.NewInternal(op, "the reply is not a user list")
	}
	users, ok := reply["users"].([]interface{})
	if !ok {
		return nil, errors.NewInternal(op, "the reply has no users list")
	}
	if len(users) == 0 {
		return nil, errors.NewNotFound(op, "user not found")
	}
	for _, entry := range users {
		if user, ok := entry.(map[string]interface{}); ok && matches(user) {
			return user, nil
		}
	}
	return nil, errors.NewInternal(op, "the server did not apply the user filter")
}
