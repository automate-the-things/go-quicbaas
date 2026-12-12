package service

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
)

// fakeCatalogList emulates the catalog's raw paging: keys in byte order, the
// cursor is the position of the last key returned (ListByPrefix uses the key
// itself; ListByTag a base64 index key), and HasMore says a key follows.
func fakeCatalogList(keys []string, encode func(string) string) func(string, int) (*catalog.ListResult, error) {
	return func(cursor string, n int) (*catalog.ListResult, error) {
		res := &catalog.ListResult{Total: -1}
		passed := cursor == ""
		for _, k := range keys {
			if !passed {
				passed = encode(k) == cursor
				continue
			}
			if len(res.Keys) == n {
				res.HasMore = true
				break
			}
			res.Keys = append(res.Keys, k)
		}
		if res.HasMore {
			res.NextCursor = encode(res.Keys[len(res.Keys)-1])
		}
		return res, nil
	}
}

// listAll pages through the fake catalog as owner with the given limit and
// returns every page's keys and cursor.
func listAll(t *testing.T, keys []string, owner map[string]string, caller string, limit int, encode func(string) string) ([][]string, []string) {
	t.Helper()
	list := fakeCatalogList(keys, encode)
	var pages [][]string
	var cursors []string
	cursor := ""
	for i := 0; i < 20; i++ {
		first, err := list(cursor, limit+1)
		require.NoError(t, err)
		var page []string
		accept := func(key string, keep bool) (bool, error) {
			if !tenantMayAccess(caller, owner[key]) {
				return false, nil
			}
			if keep {
				page = append(page, key)
			}
			return true, nil
		}
		next, more, err := pageAuthorized(list, encode, limit, first, accept)
		require.NoError(t, err)
		pages = append(pages, page)
		cursors = append(cursors, next)
		if !more {
			require.Empty(t, next, "no cursor without more results")
			return pages, cursors
		}
		cursor = next
	}
	t.Fatal("paging did not terminate")
	return nil, nil
}

func identity(s string) string { return s }

func tagCursor(s string) string {
	return base64.StdEncoding.EncodeToString([]byte("idx:tag:t:v:" + s))
}

// TestPageAuthorized_CursorSurvivesConcurrentInsert inserts another
// tenant's key ahead of the last returned entry after the first catalog page
// was read (a concurrent PutObject). The cursor must still name the last
// returned entry, never the inserted key, so the next page neither leaks
// the filtered key's position nor repeats an entry.
func TestPageAuthorized_CursorSurvivesConcurrentInsert(t *testing.T) {
	for name, encode := range map[string]func(string) string{"prefix": identity, "tag": tagCursor} {
		t.Run(name, func(t *testing.T) {
			owner := map[string]string{"ns:a": "t1", "ns:b": "t1", "ns:c": "t2", "ns:d": "t1", "ns:a0": "t2"}
			keys := []string{"ns:a", "ns:b", "ns:c", "ns:d"}
			list := func(cursor string, n int) (*catalog.ListResult, error) {
				return fakeCatalogList(keys, encode)(cursor, n)
			}
			first, err := list("", 3)
			require.NoError(t, err)
			// The concurrent write lands between the two catalog reads.
			keys = []string{"ns:a", "ns:a0", "ns:b", "ns:c", "ns:d"}

			var page []string
			accept := func(key string, keep bool) (bool, error) {
				if !tenantMayAccess("t1", owner[key]) {
					return false, nil
				}
				if keep {
					page = append(page, key)
				}
				return true, nil
			}
			next, more, err := pageAuthorized(list, encode, 2, first, accept)
			require.NoError(t, err)
			require.Equal(t, []string{"ns:a", "ns:b"}, page)
			require.True(t, more)
			require.Equal(t, encode("ns:b"), next, "cursor names the last returned entry")

			rest, err := list(next, 10)
			require.NoError(t, err)
			require.Equal(t, []string{"ns:c", "ns:d"}, rest.Keys, "no entry repeats on the next page")
		})
	}
}

// TestTagListCursor_MatchesCatalogTagIndex pins tagListCursor to the
// catalog's tag-index cursor encoding.
func TestTagListCursor_MatchesCatalogTagIndex(t *testing.T) {
	require.Equal(t, tagCursor("ns:a/b"), tagListCursor("t", "v")("ns:a/b"))
}

// The cursor of a filtered page is never a key the tenant filter hid
// (Codex round 13 P0, object-list cursors): tenant A pages over k1 (A),
// k2 (B), k3 (B), k4 (A) and a registry key with limit 1 and sees only its
// own keys and cursors.
func TestListObjects_CursorNeverNamesFilteredKeys(t *testing.T) {
	keys := []string{"k1", "k2", "k3", "k4", "registry_manifest:x"}
	owner := map[string]string{"k1": "tenant-a", "k2": "tenant-b", "k3": "tenant-b", "k4": "tenant-a", "registry_manifest:x": "registry"}
	for name, enc := range map[string]func(string) string{"prefix": identity, "tag": tagCursor} {
		t.Run(name, func(t *testing.T) {
			pages, cursors := listAll(t, keys, owner, "tenant-a", 1, enc)
			require.Equal(t, [][]string{{"k1"}, {"k4"}}, pages)
			require.Equal(t, []string{enc("k1"), ""}, cursors)
			for _, c := range cursors {
				for _, hidden := range []string{"k2", "k3", "registry_manifest:x"} {
					require.NotEqual(t, enc(hidden), c, "cursor names a hidden key")
				}
			}
		})
	}
}

// A page that ends before hidden keys and has no accessible key after them
// reports no more results and no cursor.
func TestListByTag_TrailingHiddenKeysEndListing(t *testing.T) {
	keys := []string{"a1", "b1", "b2"}
	owner := map[string]string{"a1": "tenant-a", "b1": "tenant-b", "b2": "tenant-b"}
	pages, cursors := listAll(t, keys, owner, "tenant-a", 1, tagCursor)
	require.Equal(t, [][]string{{"a1"}}, pages)
	require.Equal(t, []string{""}, cursors)

	// With a larger page that stops mid-batch the cursor is a1's own
	// position, not b2's.
	keys = []string{"a1", "b1", "a2", "a3"}
	owner["a2"], owner["a3"] = "tenant-a", "tenant-a"
	pages, cursors = listAll(t, keys, owner, "tenant-a", 2, identity)
	require.Equal(t, [][]string{{"a1", "a2"}, {"a3"}}, pages)
	require.Equal(t, []string{"a2", ""}, cursors)
}
