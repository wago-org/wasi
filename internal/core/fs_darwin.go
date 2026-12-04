//go:build darwin

package core

import (
	"os"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/wago-org/wasi/internal/fileio"
	"github.com/wago-org/wasi/internal/filetimes"
	"golang.org/x/sys/unix"
)

func hostMountRoot(_ *os.File, host string) (string, error) { return host, nil }

const (
	guestBackslashSeparator    = false
	hostOpenReadOnly           = unix.O_RDONLY
	hostOpenDirectory          = unix.O_DIRECTORY
	hostOpenNoFollow           = unix.O_NOFOLLOW
	hostOpenNonblock           = unix.O_NONBLOCK
	hostOpenCanCreateDirectory = false
	hostOpenWriteAttributes    = 0
)

func openPreopen(path string, _ bool) (*os.File, error) { return os.Open(path) }

func openAt(d *fdEntry, name string, flags int, mode uint32) (*os.File, uint64) {
	return openAtDarwin(d, name, flags, mode, 0)
}

// openAtDarwin resolves every symlink from the preopen descriptor while
// opening every component with O_NOFOLLOW. O_RESOLVE_BENEATH is unavailable
// before macOS 15 and older kernels silently ignore its numeric flag, so a
// descriptor walk is required to preserve confinement on macOS 14.
func openAtDarwin(d *fdEntry, name string, flags int, mode uint32, symlinks int) (*os.File, uint64) {
	return walkAtDarwin(d, name, flags, mode, symlinks, nil)
}

// visitLeaf, when present, operates on a pinned parent and a no-follow leaf.
func walkAtDarwin(d *fdEntry, name string, flags int, mode uint32, symlinks int, visitLeaf func(*os.File, string) uint64) (*os.File, uint64) {
	if symlinks > 40 {
		return nil, wasiELoop
	}
	if flags&unix.O_CREAT == 0 {
		mode = 0
	}
	current := (*os.File)(nil)
	var parentInline [8]*os.File
	parents := parentInline[:0]
	defer func() {
		if current != nil {
			_ = current.Close()
		}
		for _, parent := range parents {
			_ = parent.Close()
		}
	}()
	rootFD, err := darwinDup(int(d.file.Fd()))
	if err != nil {
		return nil, errno(err)
	}
	current = os.NewFile(uintptr(rootFD), d.file.Name())
	parts := strings.Split(name, "/")
	resolved := make([]string, 0, len(parts))
	retainParents := false
	for _, part := range parts {
		if part == ".." {
			retainParents = true
			break
		}
	}
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if len(parents) == 0 {
				return nil, wasiENotcapable
			}
			_ = current.Close()
			current = parents[len(parents)-1]
			parents = parents[:len(parents)-1]
			resolved = resolved[:len(resolved)-1]
			continue
		}
		last := i == len(parts)-1
		if retainParents && !last && len(parents) >= maxPinnedPathDepth {
			return nil, wasiENametoolong
		}
		openFlags := unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW
		openMode := uint32(0)
		if last {
			openFlags = flags | unix.O_CLOEXEC
			openMode = mode
			if flags&unix.O_SYMLINK == 0 {
				openFlags |= unix.O_NOFOLLOW
			}
		}
		var target string
		if last && visitLeaf != nil {
			link, isSymlink, code := darwinReadlink(current, part)
			if code != wasiOK {
				return nil, code
			}
			if !isSymlink {
				return nil, visitLeaf(current, part)
			}
			target = link
		} else {
			fd, openErr := darwinOpenat(int(current.Fd()), part, openFlags, openMode)
			if openErr == nil {
				next := os.NewFile(uintptr(fd), part)
				if last {
					_ = current.Close()
					current = nil
					return next, wasiOK
				}
				if retainParents {
					parents = append(parents, current)
				} else {
					_ = current.Close()
				}
				current = next
				resolved = append(resolved, part)
				continue
			}

			var isSymlink bool
			var linkCode uint64
			target, isSymlink, linkCode = darwinReadlink(current, part)
			if linkCode != wasiOK {
				return nil, linkCode
			}
			if !isSymlink {
				return nil, capabilityErr(openErr)
			}
			if last && flags&(unix.O_NOFOLLOW|unix.O_SYMLINK) != 0 {
				return nil, errno(openErr)
			}
		}
		remaining := parts[i+1:]
		resolvedName, code := darwinResolveLink(resolved, target, remaining)
		if code != wasiOK {
			return nil, code
		}
		_ = current.Close()
		current = nil
		for _, parent := range parents {
			_ = parent.Close()
		}
		parents = nil
		return walkAtDarwin(d, resolvedName, flags, mode, symlinks+1, visitLeaf)
	}
	if visitLeaf != nil {
		return nil, visitLeaf(current, ".")
	}
	fd, err := darwinOpenat(int(current.Fd()), ".", flags|unix.O_CLOEXEC|unix.O_NOFOLLOW, mode)
	if err != nil {
		return nil, capabilityErr(err)
	}
	return os.NewFile(uintptr(fd), name), wasiOK
}

func darwinReadlink(parent *os.File, name string) (string, bool, uint64) {
	buf := make([]byte, 4096)
	n, err := darwinReadlinkat(int(parent.Fd()), name, buf)
	if err != nil {
		if err == syscall.EINVAL {
			return "", false, wasiOK
		}
		return "", false, errno(err)
	}
	if n == len(buf) {
		return "", false, wasiENametoolong
	}
	return string(buf[:n]), true, wasiOK
}

func darwinResolveLink(prefix []string, target string, remaining []string) (string, uint64) {
	if path.IsAbs(target) {
		return "", wasiENotcapable
	}
	// Keep target components intact; they must be looked up before any
	// subsequent parent step, including components inside the link target.
	parts := append([]string(nil), prefix...)
	parts = append(parts, target)
	parts = append(parts, remaining...)
	return strings.Join(parts, "/"), wasiOK
}

func openMetadataAt(d *fdEntry, name string, follow bool) (*os.File, uint64) {
	flags := unix.O_EVTONLY
	if !follow {
		flags |= unix.O_SYMLINK
	}
	return openAt(d, name, flags, 0)
}

func directoryEntryInfo(parent *fdEntry, entry os.DirEntry) (os.FileInfo, uint64) {
	f, code := openMetadataAt(parent, entry.Name(), false)
	if code != wasiOK {
		return nil, code
	}
	defer f.Close()
	info, err := f.Stat()
	return info, errno(err)
}

func hostFileStat(info os.FileInfo) (dev, ino, nlink uint64, atim, ctim int64) {
	dev, ino, nlink = 1, 1, 1
	atim, ctim = info.ModTime().UnixNano(), info.ModTime().UnixNano()
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		dev, ino, nlink = uint64(st.Dev), st.Ino, uint64(st.Nlink)
		atim = st.Atimespec.Sec*1e9 + st.Atimespec.Nsec
		ctim = st.Ctimespec.Sec*1e9 + st.Ctimespec.Nsec
	}
	return
}

func hostAccessTime(info os.FileInfo) time.Time {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Atimespec.Sec, st.Atimespec.Nsec)
	}
	return info.ModTime()
}

func setFileTimes(file *os.File, times []time.Time) error {
	return filetimes.SetFile(file, times[0], times[1])
}

func setPathTimes(parent *os.File, leaf string, times []time.Time, noFollow bool) error {
	flags := unix.O_EVTONLY | unix.O_CLOEXEC
	if noFollow {
		flags |= unix.O_SYMLINK
	}
	fd, err := darwinOpenat(int(parent.Fd()), leaf, flags, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), leaf)
	defer file.Close()
	return setFileTimes(file, times)
}

func hostInode(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}

func setHostFileFlags(_ *fdEntry, file *os.File, flags uint16) error {
	current, err := darwinFcntlInt(file.Fd(), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	current &^= unix.O_APPEND | unix.O_NONBLOCK
	if flags&1 != 0 {
		current |= unix.O_APPEND
	}
	if flags&4 != 0 {
		current |= unix.O_NONBLOCK
	}
	_, err = darwinFcntlInt(file.Fd(), unix.F_SETFL, current)
	return err
}

func appendWriteAt(file *os.File, b []byte, offset int64) (int, error) {
	return writeFileAt(file, b, offset)
}

func writeFileAt(file *os.File, b []byte, offset int64) (int, error) {
	for {
		n, err := darwinPwrite(int(file.Fd()), b, offset)
		if err != unix.EINTR {
			return n, err
		}
	}
}

func makeDirectoryAt(parent *os.File, name string, mode uint32) error {
	return darwinMkdirat(int(parent.Fd()), name, mode)
}

func linkAt(oldParent *os.File, oldName string, newParent *os.File, newName string) error {
	return darwinLinkat(int(oldParent.Fd()), oldName, int(newParent.Fd()), newName, 0)
}

func readlinkAt(parent *os.File, name string, buf []byte) (int, error) {
	return darwinReadlinkat(int(parent.Fd()), name, buf)
}

func removeAt(parent *os.File, name string, directory bool) error {
	flags := 0
	if directory {
		flags = unix.AT_REMOVEDIR
	}
	return darwinUnlinkat(int(parent.Fd()), name, flags)
}

func renameAt(oldParent *os.File, oldName string, newParent *os.File, newName string) uint64 {
	if strings.HasSuffix(oldName, "/") || strings.HasSuffix(newName, "/") {
		return renameTrailingAtDarwin(int(oldParent.Fd()), oldName, int(newParent.Fd()), newName, darwinRenameatxNp)
	}
	err := darwinRenameat(int(oldParent.Fd()), oldName, int(newParent.Fd()), newName)
	// renameat(2) permits EEXIST for a non-empty target directory, but WASI expects ENOTEMPTY.
	if err == unix.EEXIST {
		return wasiENotempty
	}
	return errno(err)
}

func renameTrailingAtDarwin(oldFD int, oldName string, newFD int, newName string, rename func(int, string, int, string, uint32) error) uint64 {
	// Classic Darwin rename follows directory symlinks with a trailing slash.
	// Require the kernel's no-follow flag so the pinned parent remains the
	// capability boundary. Older kernels without this flag return ENOTSUP;
	// there is no unflagged retry or metadata-check/mutation race fallback.
	err := rename(oldFD, oldName, newFD, newName, unix.RENAME_NOFOLLOW_ANY)
	if err == unix.ENOTSUP {
		return wasiENotsup
	}
	if err == unix.EINVAL || err == unix.ENOSYS {
		// EINVAL can also describe a supported, invalid rename (such as '.').
		// Invalid descriptors and empty paths provide a non-mutating probe:
		// kernels reject unsupported flags before resolving either pathname.
		probe := rename(-1, "", -1, "", unix.RENAME_NOFOLLOW_ANY)
		if probe == unix.EINVAL || probe == unix.ENOSYS || probe == unix.ENOTSUP {
			return wasiENotsup
		}
	}
	if err == unix.EEXIST {
		return wasiENotempty
	}
	return errno(err)
}

func symlinkAt(target string, parent *os.File, name string) error {
	return darwinSymlinkat(target, int(parent.Fd()), name)
}

func linkAtFollow(oldDir *fdEntry, oldName string, newParent *os.File, newLeaf string) uint64 {
	err := fileio.LinkAtBeneath(darwinLinkat, oldDir.file, oldName, newParent, newLeaf)
	if err == unix.EINVAL || err == unix.ENOTSUP {
		// Older kernels reject AT_RESOLVE_BENEATH on linkat. Resolve the
		// source with pinned directory handles and use a no-follow linkat.
		// A racing replacement cannot make this final syscall follow a link.
		_, code := walkAtDarwin(oldDir, oldName, unix.O_RDONLY, 0, 0, func(parent *os.File, leaf string) uint64 {
			return errno(linkAt(parent, leaf, newParent, newLeaf))
		})
		return code
	}
	if err == fileio.DarwinErrNotCapable {
		return wasiENotcapable
	}
	return errno(err)
}

func allocateFile(file *os.File, offset, length int64) error {
	if offset < 0 || length < 0 || offset > int64(maxInt64Value)-length {
		return unix.EINVAL
	}
	end := offset + length
	var info unix.Stat_t
	if err := darwinFstat(int(file.Fd()), &info); err != nil {
		return err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG {
		store := unix.Fstore_t{Flags: unix.F_ALLOCATEALL, Posmode: unix.F_PEOFPOSMODE, Length: end}
		return darwinFcntlFstore(file.Fd(), unix.F_PREALLOCATE, &store)
	}
	flags, err := darwinFcntlInt(file.Fd(), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	if flags&unix.O_ACCMODE == unix.O_RDONLY {
		return unix.EBADF
	}
	if info.Blocks < 0 || info.Blocks > int64(maxInt64Value)/512 {
		return unix.EOVERFLOW
	}
	// st_blocks counts allocated 512-byte blocks, including preallocation.
	// Logical size cannot measure physical EOF: a sparse file may be much larger.
	allocated := info.Blocks * 512
	// Aggregate block counts can include reservations past logical EOF, so they
	// cannot prove that the existing portion of this range has no holes.
	if err := requireDarwinBacking(file, offset, end, info.Size); err != nil {
		return err
	}
	if end > allocated {
		// F_PEOFPOSMODE requires offset zero and adds Length to physical EOF.
		// Request only the missing capacity, so repeated calls do not grow it.
		store := unix.Fstore_t{Flags: unix.F_ALLOCATEALL, Posmode: unix.F_PEOFPOSMODE, Length: end - allocated}
		if err := darwinFcntlFstore(file.Fd(), unix.F_PREALLOCATE, &store); err != nil {
			return err
		}
	}
	if info.Size < end {
		return setFileSize(file, end)
	}
	return nil
}

// requireDarwinBacking conservatively accepts only existing ranges for which
// the filesystem reports no holes. SEEK_HOLE may report unwritten allocated
// extents as holes; reject these too rather than infer backing from st_blocks.
// F_PREALLOCATE cannot select an arbitrary existing hole without changing data.
func requireDarwinBacking(file *os.File, offset, end, size int64) error {
	if offset >= size || offset == end {
		return nil
	}
	existingEnd := end
	if existingEnd > size {
		existingEnd = size
	}
	fd := int(file.Fd())
	original, err := darwinSeek(fd, 0, unix.SEEK_CUR)
	if err != nil {
		return err
	}
	hole, queryErr := darwinSeek(fd, offset, unix.SEEK_HOLE)
	// Both successful and failed queries must leave the caller's offset intact.
	if _, err := darwinSeek(fd, original, unix.SEEK_SET); err != nil {
		return err
	}
	if queryErr != nil {
		switch queryErr {
		case unix.EINVAL, unix.EOPNOTSUPP, unix.ENOTTY, unix.ENOSYS:
			return unix.EOPNOTSUPP
		default:
			return queryErr
		}
	}
	if hole < existingEnd {
		return unix.EOPNOTSUPP
	}
	return nil
}

func setFileSize(file *os.File, size int64) error { return fileio.Truncate(file, size) }
