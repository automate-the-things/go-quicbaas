package unit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// maxSymlinks is how many symbolic links one path may lead through, as in the
// kernel.
const maxSymlinks = 40

// buildView gives this process, which is alone in a mount namespace, a root
// that holds the mounts of its view and nothing else.
func buildView(st *childState) error {
	// Nothing mounted from here on is seen outside, nor the reverse.
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make the mounts private: %w", err)
	}
	// Every source is taken while the node's tree is still in sight.
	trees := make([]viewTree, len(st.cfg.View))
	for i, m := range st.cfg.View {
		tree, err := takeTree(m)
		if err != nil {
			return fmt.Errorf("%s: %w", m.Path, err)
		}
		trees[i] = tree
	}
	root, err := enterEmptyRoot()
	if err != nil {
		return err
	}
	for i, m := range st.cfg.View {
		if err := attachTree(root, m, trees[i]); err != nil {
			return fmt.Errorf("%s: %w", m.Path, err)
		}
	}
	if err := unix.MountSetattr(root, "", unix.AT_EMPTY_PATH, &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY}); err != nil {
		return fmt.Errorf("make the root read-only: %w", err)
	}
	return nil
}

// viewTree is a mount attached nowhere yet.
type viewTree struct {
	fd  int
	dir bool
}

// takeTree clones the mount of m's source with the attributes it has in the
// view.
func takeTree(m viewMount) (viewTree, error) {
	fd := childProgramFD
	if !m.Program {
		source, err := openSource(m.Path)
		if err != nil {
			return viewTree{}, err
		}
		fd = source
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return viewTree{}, fmt.Errorf("stat: %w", err)
	}
	attr := unix.MountAttr{Attr_set: unix.MOUNT_ATTR_NOSUID | unix.MOUNT_ATTR_NODEV, Propagation: unix.MS_PRIVATE}
	switch stat.Mode & unix.S_IFMT {
	case unix.S_IFCHR, unix.S_IFBLK:
		attr.Attr_set &^= unix.MOUNT_ATTR_NODEV
		fallthrough
	case unix.S_IFIFO:
		if !m.Writable {
			return viewTree{}, errors.New("a device or named pipe cannot be held read-only, and the policy does not make it writable")
		}
	}
	if !m.Writable {
		attr.Attr_set |= unix.MOUNT_ATTR_RDONLY
	}
	if !m.Program {
		tree, err := unix.OpenTree(fd, "", unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC|unix.AT_EMPTY_PATH|unix.AT_RECURSIVE)
		if err != nil {
			return viewTree{}, fmt.Errorf("clone the mount: %w", err)
		}
		_ = unix.Close(fd)
		fd = tree
	}
	if err := unix.MountSetattr(fd, "", unix.AT_EMPTY_PATH|unix.AT_RECURSIVE, &attr); err != nil {
		return viewTree{}, fmt.Errorf("restrict the mount: %w", err)
	}
	return viewTree{fd: fd, dir: stat.Mode&unix.S_IFMT == unix.S_IFDIR}, nil
}

// openSource opens a path of the node. Symbolic links are followed only where
// none but root can have made them (resolveTrusted), so a unit cannot turn a
// path it may write into another one at its next launch.
func openSource(path string) (int, error) {
	resolved, err := resolveTrusted(path)
	if err != nil {
		return -1, err
	}
	return openNoSymlinks(unix.AT_FDCWD, resolved)
}

func openNoSymlinks(dirfd int, path string) (int, error) {
	fd, err := unix.Openat2(dirfd, path, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return -1, fmt.Errorf("open: %w", err)
	}
	return fd, nil
}

// resolveTrusted replaces the symbolic links of an absolute path. It refuses
// a link in a directory that, or a parent of which, somebody other than root
// can change.
func resolveTrusted(path string) (string, error) {
	resolved, trusted, links := "/", true, 0
	rest := strings.Split(strings.TrimPrefix(filepath.Clean(path), "/"), "/")
	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]
		if name == "" || name == "." {
			continue
		}
		var dir unix.Stat_t
		if err := unix.Lstat(resolved, &dir); err != nil {
			return "", &os.PathError{Op: "lstat", Path: resolved, Err: err}
		}
		trusted = trusted && dir.Uid == 0 && dir.Mode&0o022 == 0
		next := filepath.Join(resolved, name)
		var stat unix.Stat_t
		if err := unix.Lstat(next, &stat); err != nil {
			return "", &os.PathError{Op: "lstat", Path: next, Err: err}
		}
		if stat.Mode&unix.S_IFMT != unix.S_IFLNK {
			resolved = next
			continue
		}
		if !trusted {
			return "", fmt.Errorf("%s is a symbolic link that not only root can change", next)
		}
		if links++; links > maxSymlinks {
			return "", &os.PathError{Op: "resolve", Path: path, Err: unix.ELOOP}
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			resolved = "/"
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return resolved, nil
}

// enterEmptyRoot makes an empty file system the root and lets go of the
// node's tree. It returns the new root.
func enterEmptyRoot() (int, error) {
	fs, err := unix.Fsopen("tmpfs", unix.FSOPEN_CLOEXEC)
	if err != nil {
		return -1, fmt.Errorf("open a tmpfs: %w", err)
	}
	defer func() { _ = unix.Close(fs) }()
	if err := unix.FsconfigSetString(fs, "mode", "0755"); err != nil {
		return -1, fmt.Errorf("configure the root: %w", err)
	}
	if err := unix.FsconfigCreate(fs); err != nil {
		return -1, fmt.Errorf("create the root: %w", err)
	}
	root, err := unix.Fsmount(fs, unix.FSMOUNT_CLOEXEC, unix.MOUNT_ATTR_NOSUID|unix.MOUNT_ATTR_NODEV|unix.MOUNT_ATTR_NOEXEC)
	if err != nil {
		return -1, fmt.Errorf("mount the root: %w", err)
	}
	// It is mounted over the present root, so no directory of the node is
	// needed for it. pivot_root(".", ".") then puts the old root over the
	// new one, and the detach takes it off (pivot_root(2)).
	if err := unix.MoveMount(root, "", unix.AT_FDCWD, "/", unix.MOVE_MOUNT_F_EMPTY_PATH); err != nil {
		return -1, fmt.Errorf("attach the root: %w", err)
	}
	if err := unix.Fchdir(root); err != nil {
		return -1, fmt.Errorf("enter the root: %w", err)
	}
	if err := unix.PivotRoot(".", "."); err != nil {
		return -1, fmt.Errorf("change the root: %w", err)
	}
	if err := unix.Unmount(".", unix.MNT_DETACH); err != nil {
		return -1, fmt.Errorf("let go of the node's root: %w", err)
	}
	if err := unix.Chdir("/"); err != nil {
		return -1, fmt.Errorf("enter the root: %w", err)
	}
	return root, nil
}

// attachTree puts a tree at m's path beneath root.
func attachTree(root int, m viewMount, tree viewTree) error {
	rel := strings.TrimPrefix(m.Path, "/")
	if m.Create {
		if err := makeMountPoint(root, rel, tree.dir); err != nil {
			return fmt.Errorf("make the mount point: %w", err)
		}
	}
	target, err := openNoSymlinks(root, rel)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(target) }()
	if err := unix.MoveMount(tree.fd, "", target, "", unix.MOVE_MOUNT_F_EMPTY_PATH|unix.MOVE_MOUNT_T_EMPTY_PATH); err != nil {
		return fmt.Errorf("mount: %w", err)
	}
	_ = unix.Close(tree.fd)
	return nil
}

// makeMountPoint makes rel, a directory or an empty file, and its parents in
// the new root, which holds only what this process has put there.
func makeMountPoint(root int, rel string, dir bool) error {
	old := unix.Umask(0)
	defer unix.Umask(old)
	parts := strings.Split(rel, "/")
	for i := range parts {
		at := strings.Join(parts[:i+1], "/")
		if i == len(parts)-1 && !dir {
			fd, err := unix.Openat(root, at, unix.O_CREAT|unix.O_EXCL|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o444)
			if err != nil {
				return err
			}
			return unix.Close(fd)
		}
		if err := unix.Mkdirat(root, at, 0o755); err != nil && !errors.Is(err, unix.EEXIST) {
			return err
		}
	}
	return nil
}
