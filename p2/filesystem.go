package p2

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/fileio"
	"github.com/wago-org/wasi/internal/socketnet"
)

const (
	directoryStreamResource uint32 = 8
	fileStreamRepMin        uint32 = 0x10000
)

const (
	fsErrAccess uint32 = iota
	fsErrWouldBlock
	fsErrAlready
	fsErrBadDescriptor
	fsErrBusy
	fsErrDeadlock
	fsErrQuota
	fsErrExist
	fsErrFileTooLarge
	fsErrIllegalByteSequence
	fsErrInProgress
	fsErrInterrupted
	fsErrInvalid
	fsErrIO
	fsErrIsDirectory
	fsErrLoop
	fsErrTooManyLinks
	fsErrMessageSize
	fsErrNameTooLong
	fsErrNoDevice
	fsErrNoEntry
	fsErrNoLock
	fsErrInsufficientMemory
	fsErrInsufficientSpace
	fsErrNotDirectory
	fsErrNotEmpty
	fsErrNotRecoverable
	fsErrUnsupported
	fsErrNoTTY
	fsErrNoSuchDevice
	fsErrOverflow
	fsErrNotPermitted
	fsErrPipe
	fsErrReadOnly
	fsErrInvalidSeek
	fsErrTextFileBusy
	fsErrCrossDevice
)

const (
	descriptorUnknown uint32 = iota
	descriptorBlockDevice
	descriptorCharacterDevice
	descriptorDirectory
	descriptorFIFO
	descriptorSymbolicLink
	descriptorRegularFile
	descriptorSocket
)

type filesystemMount struct {
	guest string
	host  string
	flags uint32
	base  *os.File
}

type descriptorNode struct {
	file     *os.File
	mount    int
	flags    uint32
	isDir    bool
	append   *appendTarget
	position fileio.Position
}

type appendTarget struct {
	mu sync.Mutex
}

// A fixed lock table makes append atomic across independently opened
// descriptors (including descriptors owned by different instances) without
// allocating a lock for every open. Collisions only serialize unrelated files.
var appendTargets [256]appendTarget

func appendTargetForIdentity(dev, ino uint64) *appendTarget {
	key := dev*0x9e3779b97f4a7c15 ^ ino*0xbf58476d1ce4e5b9
	return &appendTargets[byte(key^(key>>32))]
}

func appendTargetForNewFile(f *os.File, info fs.FileInfo, query func(*os.File, fs.FileInfo) (*appendTarget, error)) (*appendTarget, error) {
	target, err := query(f, info)
	if err != nil {
		f.Close()
	}
	return target, err
}

type fileStream struct {
	mu         sync.Mutex
	file       *os.File
	socket     *socketnet.TCPConn
	input      *asyncInput
	httpOutput OutputStream
	onDrop     func()
	pos        int64
	position   *fileio.Position
	read       bool
	closed     bool // EOF observed; guarded by mu
	append     *appendTarget
}

type directoryStream struct {
	reader directoryReadState
	mu     sync.Mutex
	file   *os.File
}

type filesystemState struct {
	mu         sync.Mutex
	resources  *component.HandleTable
	mounts     []filesystemMount
	descs      map[uint32]*descriptorNode
	streams    map[uint32]*fileStream
	stdStreams uint32
	dirs       map[uint32]*directoryStream
	nextDesc   uint32
	nextStream uint32
	nextDir    uint32
	limits     Limits
	wall       func() time.Time
	ioState    *hostState
}

func requireDirectoryMutation(n *descriptorNode) error {
	if n == nil || n.flags&(1<<5) == 0 {
		return hostFS.EROFS
	}
	return nil
}

func validateChildFlags(baseFlags, requested, openFlags uint32) error {
	if requested&^uint32(0x3f) != 0 {
		return hostFS.EINVAL
	}
	if requested&1 != 0 && baseFlags&1 == 0 || requested&2 != 0 && baseFlags&2 == 0 || requested&(1<<5) != 0 && baseFlags&(1<<5) == 0 {
		return hostFS.EROFS
	}
	if requested&0x1c != 0 && baseFlags&2 == 0 {
		return hostFS.EROFS
	}
	if openFlags&(1<<3) != 0 && requested&2 == 0 {
		return hostFS.EINVAL
	}
	if (openFlags&(1|1<<3) != 0 || requested&2 != 0) && baseFlags&(1<<5) == 0 {
		return hostFS.EROFS
	}
	return nil
}

func checkedOffset(offset uint64) (int64, error) {
	if offset > math.MaxInt64 {
		return 0, hostFS.EOVERFLOW
	}
	return int64(offset), nil
}

func newFilesystem(configured []Preopen, limits Limits) *filesystemState {
	mounts := make([]filesystemMount, 0, len(configured))
	for _, mount := range configured {
		var flags uint32
		if mount.Read {
			flags |= 1
		}
		if mount.Write {
			flags |= 2
		}
		if mount.MutateDirectory {
			flags |= 1 << 5
		}
		mounts = append(mounts, filesystemMount{guest: mount.GuestPath, host: mount.HostPath, flags: flags})
	}
	slices.SortFunc(mounts, func(a, b filesystemMount) int { return strings.Compare(a.guest, b.guest) })
	return &filesystemState{mounts: mounts, nextDesc: 1, nextStream: fileStreamRepMin, nextDir: 1, limits: limits.normalized(), wall: time.Now}
}

func prepareFilesystem(configured []Preopen, limits Limits) (*filesystemState, error) {
	s := newFilesystem(configured, limits)
	for i := range s.mounts {
		mount := &s.mounts[i]
		f, err := openPreopenDirectory(mount.host, mount.flags&(2|1<<5) != 0)
		if err != nil {
			s.closeMounts()
			return nil, fmt.Errorf("wasi p2: preopen %q: %w", mount.guest, err)
		}
		info, err := f.Stat()
		if err != nil || !info.IsDir() {
			f.Close()
			s.closeMounts()
			if err != nil {
				return nil, fmt.Errorf("wasi p2: preopen %q: %w", mount.guest, err)
			}
			return nil, fmt.Errorf("wasi p2: preopen %q host path is not a directory", mount.guest)
		}
		mount.base = f
	}
	return s, nil
}

func (s *filesystemState) closeMounts() {
	for i := range s.mounts {
		if s.mounts[i].base != nil {
			_ = s.mounts[i].base.Close()
			s.mounts[i].base = nil
		}
	}
}

func (s *filesystemState) addDesc(n *descriptorNode) (uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if uint32(len(s.descs)) >= s.limits.MaxDescriptors || s.nextDesc == math.MaxUint32 {
		return 0, hostFS.EMFILE
	}
	if !n.isDir && n.append == nil {
		info, err := n.file.Stat()
		if err != nil {
			return 0, err
		}
		n.append, err = appendTargetForFile(n.file, info)
		if err != nil {
			return 0, err
		}
	}
	rep := s.nextDesc
	s.nextDesc++
	if s.descs == nil {
		s.descs = make(map[uint32]*descriptorNode)
	}
	s.descs[rep] = n
	return rep, nil
}

func (s *filesystemState) desc(rep uint32) (*descriptorNode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.descs[rep]
	if n == nil {
		return nil, fmt.Errorf("unknown descriptor rep %d", rep)
	}
	return n, nil
}

func (s *filesystemState) addStream(n *fileStream) (uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if uint32(len(s.streams))+s.stdStreams >= s.limits.MaxStreams || s.nextStream == math.MaxUint32 {
		return 0, hostFS.EMFILE
	}
	rep := s.nextStream
	s.nextStream++
	if s.streams == nil {
		s.streams = make(map[uint32]*fileStream)
	}
	s.streams[rep] = n
	return rep, nil
}

func (s *filesystemState) addOwnedStream(tag uint32, stream *fileStream) (uint32, error) {
	rep, err := s.addStream(stream)
	if err != nil {
		return 0, errors.Join(err, stream.close())
	}
	handle, err := s.resources.TryNewOwn(tag, rep)
	if err != nil {
		return 0, errors.Join(hostFS.EMFILE, s.dropStream(rep))
	}
	return handle, nil
}

func (s *filesystemState) addSocketStreams(conn *socketnet.TCPConn) ([]component.Value, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if uint32(len(s.streams))+s.stdStreams+2 > s.limits.MaxStreams ||
		s.nextStream > ^uint32(0)-2 {
		return nil, false
	}
	in, out := s.nextStream, s.nextStream+1
	input, output, ok := trySocketHandlePair(s.resources, inputStreamResource, outputStreamResource, in)
	if !ok {
		return nil, false
	}
	s.nextStream += 2
	if s.streams == nil {
		s.streams = make(map[uint32]*fileStream)
	}
	s.streams[in] = &fileStream{read: true, socket: conn, input: &asyncInput{r: conn}}
	s.streams[out] = &fileStream{socket: conn}
	return []component.Value{input, output}, true
}

func (s *filesystemState) networkInput(rep uint32) *asyncInput {
	if rep == stdinRep {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	stream := s.streams[rep]
	if stream == nil {
		return nil
	}
	return stream.input
}

func (s *filesystemState) reserveStandardStream() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if uint32(len(s.streams))+s.stdStreams >= s.limits.MaxStreams {
		return hostFS.EMFILE
	}
	s.stdStreams++
	return nil
}

func (s *filesystemState) releaseStandardStream() {
	s.mu.Lock()
	s.stdStreams--
	s.mu.Unlock()
}

func (s *filesystemState) output(rep uint32) OutputStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	stream := s.streams[rep]
	if stream == nil || stream.read {
		return nil
	}
	if stream.httpOutput != nil {
		return stream.httpOutput
	}
	if stream.socket != nil {
		return newOutput(stream.socket)
	}
	return newOutput(stream)
}

func (s *filesystemState) input(rep uint32) io.Reader {
	s.mu.Lock()
	defer s.mu.Unlock()
	stream := s.streams[rep]
	if stream == nil || !stream.read {
		return nil
	}
	return stream.file
}

func (s *fileStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.append != nil {
		s.append.mu.Lock()
		defer s.append.mu.Unlock()
		info, err := s.file.Stat()
		if err != nil {
			return 0, err
		}
		return s.position.WriteAt(s.file, p, info.Size())
	}
	n, err := s.position.WriteAt(s.file, p, s.pos)
	s.pos += int64(n)
	return n, err
}

func (s *fileStream) ReadAt(p []byte, offset int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.position.ReadAt(s.file, p, offset)
}

func (s *filesystemState) readStream(rep uint32, length uint64) ([]component.Value, error) {
	s.mu.Lock()
	stream := s.streams[rep]
	s.mu.Unlock()
	if stream == nil || !stream.read {
		return nil, fmt.Errorf("input-stream.read: unknown self %d", rep)
	}
	if length > s.limits.ioLimit() {
		length = s.limits.ioLimit()
	}
	if stream.input != nil {
		readLen := length
		if readLen > inputBufferSize {
			readLen = inputBufferSize
		}
		buf := make([]byte, int(readLen))
		n, err := stream.input.TryRead(buf)
		if err != nil && n == 0 && !errors.Is(err, ErrWouldBlock) {
			return nil, err
		}
		return []component.Value{component.ResultValue{Payload: buf[:n]}}, nil
	}
	stream.mu.Lock()
	defer stream.mu.Unlock()
	if stream.closed {
		return []component.Value{component.ResultValue{IsErr: true, Payload: component.VariantValue{Disc: 1}}}, nil
	}
	if length == 0 {
		return []component.Value{component.ResultValue{Payload: []byte{}}}, nil
	}
	const maxFileReadChunk = 1 << 20
	if length > maxFileReadChunk {
		length = maxFileReadChunk
	}
	buf := make([]byte, int(length))
	n, err := stream.position.ReadAt(stream.file, buf, stream.pos)
	stream.pos += int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("input-stream.read: %w", err)
	}
	if n == 0 {
		// Only cache closure when it is returned to the guest. A partial
		// ReadAt may return EOF before another writer appends more bytes.
		stream.closed = true
		return []component.Value{component.ResultValue{IsErr: true, Payload: component.VariantValue{Disc: 1}}}, nil
	}
	return []component.Value{component.ResultValue{Payload: buf[:n]}}, nil
}

func dupFile(f *os.File) (*os.File, error) {
	fd, err := hostFS.Dup(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.Name()), nil
}

func splitRelative(name string) ([]string, error) {
	if err := validateRelativePath(name); err != nil {
		return nil, err
	}
	clean := path.Clean(name)
	if clean == "." {
		return nil, nil
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return nil, hostFS.EPERM
	}
	return strings.Split(clean, "/"), nil
}

// openUnder resolves every intermediate component with O_NOFOLLOW. This is a
// deliberately conservative capability boundary: symlinks are rejected
// instead of risking resolution outside the mounted directory.
func openUnder(dir *os.File, name string, flags int, mode uint32) (*os.File, error) {
	parts, err := splitRelative(name)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		fd, err := hostFS.Openat(int(dir.Fd()), ".", flags|hostFS.O_NOFOLLOW|hostFS.O_CLOEXEC, mode)
		if err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(fd), dir.Name()), nil
	}
	cur, err := dupFile(dir)
	if err != nil {
		return nil, err
	}
	for _, part := range parts[:len(parts)-1] {
		fd, err := hostFS.Openat(int(cur.Fd()), part, hostFS.O_RDONLY|hostFS.O_DIRECTORY|hostFS.O_NOFOLLOW|hostFS.O_CLOEXEC, 0)
		cur.Close()
		if err != nil {
			return nil, err
		}
		cur = os.NewFile(uintptr(fd), part)
	}
	fd, err := hostFS.Openat(int(cur.Fd()), parts[len(parts)-1], flags|hostFS.O_NOFOLLOW|hostFS.O_CLOEXEC, mode)
	cur.Close()
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), descriptorFileName(dir, path.Clean(name))), nil
}

func parentUnder(dir *os.File, name string) (*os.File, string, error) {
	f, leaf, err := parentUnderRaw(dir, name)
	if err != nil {
		return nil, "", err
	}
	leaf, err = platformMutationLeaf(f, leaf)
	if err != nil {
		f.Close()
		return nil, "", err
	}
	return f, leaf, nil
}

func parentUnderRaw(dir *os.File, name string) (*os.File, string, error) {
	if name == "" {
		return nil, "", hostFS.EPERM
	}
	if err := validateRelativePath(name); err != nil {
		return nil, "", err
	}
	// Keep the original parent path until it has been resolved. Cleaning it
	// first would turn missing/../file into file and skip the missing entry.
	rawParts := strings.Split(name, "/")
	leafIndex := len(rawParts) - 1
	for leafIndex >= 0 && (rawParts[leafIndex] == "" || rawParts[leafIndex] == ".") {
		leafIndex--
	}
	if leafIndex < 0 || rawParts[leafIndex] == ".." {
		return nil, "", hostFS.EPERM
	}
	parent := strings.Join(rawParts[:leafIndex], "/")
	leaf := strings.Join(rawParts[leafIndex:], "/")
	if parent == "" {
		parent = "."
	}
	f, err := openUnderPathFlags(dir, parent, hostFS.O_RDONLY|hostFS.O_DIRECTORY, 0, 1)
	return f, leaf, err
}

func statUnder(dir *os.File, name string) (os.FileInfo, error) {
	return statUnderPathFlags(dir, name, 0)
}

func statUnderPathFlags(dir *os.File, name string, pathFlags uint32) (os.FileInfo, error) {
	if pathFlags&^uint32(1) != 0 {
		return nil, hostFS.EINVAL
	}
	if err := validateRelativePath(name); err != nil {
		return nil, err
	}
	if name == "" {
		name = "."
	}
	return platformStatUnderPathFlags(dir, name, pathFlags&1 != 0)
}

func linkUnder(oldDir *os.File, oldName string, flags uint32, newDir *os.File, newName string) error {
	if flags&^uint32(1) != 0 {
		return hostFS.EINVAL
	}
	if flags&1 != 0 {
		return linkUnderFollow(oldDir, oldName, newDir, newName)
	}
	oldParent, oldLeaf, err := parentUnder(oldDir, oldName)
	if err != nil {
		return err
	}
	defer oldParent.Close()
	newParent, newLeaf, err := parentUnder(newDir, newName)
	if err != nil {
		return err
	}
	defer newParent.Close()
	return hostFS.Linkat(int(oldParent.Fd()), oldLeaf, int(newParent.Fd()), newLeaf, 0)
}

func readlinkUnder(dir *os.File, path string) (string, error) {
	p, name, err := parentUnder(dir, path)
	if err != nil {
		return "", err
	}
	defer p.Close()
	buf := make([]byte, 4096)
	for {
		got, err := hostFS.Readlinkat(int(p.Fd()), name, buf)
		if err != nil {
			return "", err
		}
		if got < len(buf) {
			target := string(buf[:got])
			if isRootedSymlinkTarget(target) {
				return "", hostFS.EPERM
			}
			return target, nil
		}
		if len(buf) >= maxIOSize {
			return "", hostFS.ENAMETOOLONG
		}
		buf = make([]byte, len(buf)*2)
	}
}

func symlinkUnder(dir *os.File, oldPath, newPath string) error {
	if isRootedSymlinkTarget(oldPath) {
		return hostFS.EPERM
	}
	p, name, err := parentUnder(dir, newPath)
	if err != nil {
		return err
	}
	defer p.Close()
	return hostFS.Symlinkat(oldPath, int(p.Fd()), name)
}

func setTimesUnderPathFlags(dir *os.File, name string, pathFlags uint32, access, modification component.Value, now func() time.Time) error {
	if pathFlags&^uint32(1) != 0 {
		return hostFS.EINVAL
	}
	if err := validateRelativePath(name); err != nil {
		return err
	}
	if name == "" {
		name = "."
	}
	return platformSetTimesUnderPathFlags(dir, name, pathFlags&1 != 0, access, modification, now)
}

func fsError(err error) uint32 {
	if code, ok := platformFilesystemError(err); ok {
		return code
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, hostFS.ENOENT) {
		return fsErrNoEntry
	}
	// Unix EPERM also matches fs.ErrPermission, but WASI distinguishes it
	// from access denied (EACCES).
	if errors.Is(err, hostFS.EPERM) {
		return fsErrNotPermitted
	}
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, hostFS.EACCES) {
		return fsErrAccess
	}
	switch {
	case errors.Is(err, hostFS.EAGAIN):
		return fsErrWouldBlock
	case errors.Is(err, hostFS.EALREADY):
		return fsErrAlready
	case errors.Is(err, fs.ErrClosed), errors.Is(err, hostFS.EBADF):
		return fsErrBadDescriptor
	case errors.Is(err, hostFS.EBUSY):
		return fsErrBusy
	case errors.Is(err, hostFS.EDEADLK):
		return fsErrDeadlock
	case errors.Is(err, hostFS.EDQUOT):
		return fsErrQuota
	case errors.Is(err, hostFS.EEXIST):
		return fsErrExist
	case errors.Is(err, hostFS.EFBIG):
		return fsErrFileTooLarge
	case errors.Is(err, hostFS.EILSEQ):
		return fsErrIllegalByteSequence
	case errors.Is(err, hostFS.EINPROGRESS):
		return fsErrInProgress
	case errors.Is(err, hostFS.EINTR):
		return fsErrInterrupted
	case errors.Is(err, hostFS.EISDIR):
		return fsErrIsDirectory
	case errors.Is(err, hostFS.ENOTDIR):
		return fsErrNotDirectory
	case errors.Is(err, hostFS.ENOTEMPTY):
		return fsErrNotEmpty
	case errors.Is(err, hostFS.ELOOP):
		return fsErrLoop
	case errors.Is(err, hostFS.ENAMETOOLONG):
		return fsErrNameTooLong
	case errors.Is(err, hostFS.ENODEV):
		return fsErrNoDevice
	case errors.Is(err, hostFS.ENOLCK):
		return fsErrNoLock
	case errors.Is(err, hostFS.ENOMEM):
		return fsErrInsufficientMemory
	case errors.Is(err, hostFS.ENOSPC):
		return fsErrInsufficientSpace
	case errors.Is(err, hostFS.ENOTRECOVERABLE):
		return fsErrNotRecoverable
	case errors.Is(err, hostFS.ENOTSUP), errors.Is(err, hostFS.ENOSYS):
		return fsErrUnsupported
	case errors.Is(err, hostFS.ENOTTY):
		return fsErrNoTTY
	case errors.Is(err, hostFS.ENXIO):
		return fsErrNoSuchDevice
	case errors.Is(err, hostFS.EROFS):
		return fsErrReadOnly
	case errors.Is(err, hostFS.EXDEV):
		return fsErrCrossDevice
	case errors.Is(err, hostFS.EPIPE):
		return fsErrPipe
	case errors.Is(err, hostFS.ESPIPE):
		return fsErrInvalidSeek
	case errors.Is(err, hostFS.ETXTBSY):
		return fsErrTextFileBusy
	case errors.Is(err, hostFS.EINVAL):
		return fsErrInvalid
	case errors.Is(err, hostFS.EOVERFLOW):
		return fsErrOverflow
	case errors.Is(err, hostFS.EMFILE), errors.Is(err, hostFS.ENFILE):
		return fsErrQuota
	default:
		return fsErrIO
	}
}

func ok(v component.Value) []component.Value {
	return []component.Value{component.ResultValue{Payload: v}}
}
func fsFailure(err error) []component.Value {
	return []component.Value{component.ResultValue{IsErr: true, Payload: fsError(err)}}
}

func descriptorKind(info fs.FileInfo) uint32 {
	return descriptorModeKind(info.Mode())
}

func descriptorModeKind(m fs.FileMode) uint32 {
	switch {
	case m.IsDir():
		return descriptorDirectory
	case m&fs.ModeSymlink != 0:
		return descriptorSymbolicLink
	case m&fs.ModeNamedPipe != 0:
		return descriptorFIFO
	case m&fs.ModeDevice != 0 && m&fs.ModeCharDevice != 0:
		return descriptorCharacterDevice
	case m&fs.ModeDevice != 0:
		return descriptorBlockDevice
	case m&fs.ModeSocket != 0:
		return descriptorSocket
	default:
		return descriptorRegularFile
	}
}

func statValue(info fs.FileInfo) component.Value {
	nlink, atime, mtime, ctime, _, _ := hostStat(info)
	return []component.Value{descriptorKind(info), nlink, uint64(info.Size()), datetime(atime), datetime(mtime), datetime(ctime)}
}

func metadataHash(info fs.FileInfo) component.Value {
	_, _, _, _, dev, ino := hostStat(info)
	mtime := info.ModTime()
	size := uint64(info.Size())
	return []component.Value{
		mixMetadataHash(mixMetadataHash(ino^uint64(mtime.Unix())) ^ size),
		mixMetadataHash(mixMetadataHash(dev^uint64(mtime.Nanosecond())) ^ size),
	}
}

func mixMetadataHash(v uint64) uint64 {
	v ^= v >> 30
	v *= 0xbf58476d1ce4e5b9
	v ^= v >> 27
	v *= 0x94d049bb133111eb
	return v ^ (v >> 31)
}

func datetime(t time.Time) component.Value {
	if t.Unix() < 0 {
		return nil
	}
	return []component.Value{uint64(t.Unix()), uint32(t.Nanosecond())}
}

func requestedTimestamp(value component.Value, now func() time.Time) (time.Time, bool, error) {
	x, ok := value.(component.VariantValue)
	if !ok {
		return time.Time{}, false, fmt.Errorf("new-timestamp is %T", value)
	}
	switch x.Disc {
	case 0:
		return time.Time{}, false, nil
	case 1:
		return now(), true, nil
	case 2:
		fields, ok := x.Payload.([]component.Value)
		if !ok || len(fields) != 2 {
			return time.Time{}, false, hostFS.EINVAL
		}
		var seconds int64
		switch sec := fields[0].(type) {
		case int64: // WASI 0.3 instant
			seconds = sec
		case uint64: // WASI 0.2 datetime
			if sec > math.MaxInt64 {
				return time.Time{}, false, hostFS.EOVERFLOW
			}
			seconds = int64(sec)
		default:
			return time.Time{}, false, hostFS.EOVERFLOW
		}
		nanos, ok := fields[1].(uint32)
		if !ok || nanos >= 1e9 {
			return time.Time{}, false, hostFS.EOVERFLOW
		}
		return time.Unix(seconds, int64(nanos)), true, nil
	default:
		return time.Time{}, false, hostFS.EINVAL
	}
}

func syncDescriptor(n *descriptorNode, dataOnly bool) error {
	// WASI requires both sync operations to succeed without effect when the
	// descriptor was not opened for writing, even if the host cannot sync it.
	if n.flags&2 == 0 {
		return nil
	}
	if dataOnly {
		return syncFileData(n.file)
	}
	return fileio.Sync(n.file)
}

type descriptorHandles interface {
	TryNewOwn(uint32, uint32) (uint32, error)
	TakeOwn(uint32, uint32) (uint32, error)
}

func (s *filesystemState) rollbackDirectories(out []component.Value, handles descriptorHandles, tag uint32) {
	for _, value := range out {
		handle := value.([]component.Value)[0].(uint32)
		rep, err := handles.TakeOwn(tag, handle)
		if err != nil {
			continue
		}
		_ = s.closeDescriptor(context.Background(), rep)
	}
}

func (s *filesystemState) getDirectories(handles descriptorHandles) ([]component.Value, error) {
	return s.getDirectoriesWithTag(handles, descriptorResource)
}

func (s *filesystemState) getDirectoriesWithTag(handles descriptorHandles, tag uint32) ([]component.Value, error) {
	out := make([]component.Value, 0, len(s.mounts))
	for i, mount := range s.mounts {
		var f *os.File
		var err error
		if mount.base != nil {
			f, err = dupFile(mount.base)
		} else {
			f, err = openPreopenDirectory(mount.host, mount.flags&(2|1<<5) != 0)
		}
		if err != nil {
			s.rollbackDirectories(out, handles, tag)
			return nil, fmt.Errorf("preopen %q: %w", mount.guest, err)
		}
		info, err := f.Stat()
		if err != nil || !info.IsDir() {
			f.Close()
			s.rollbackDirectories(out, handles, tag)
			return nil, fmt.Errorf("preopen %q is not a directory", mount.guest)
		}
		rep, addErr := s.addDesc(&descriptorNode{file: f, mount: i, flags: mount.flags, isDir: true})
		if addErr != nil {
			f.Close()
			s.rollbackDirectories(out, handles, tag)
			return nil, addErr
		}
		h, err := handles.TryNewOwn(tag, rep)
		if err != nil {
			_ = s.closeDescriptor(context.Background(), rep)
			s.rollbackDirectories(out, handles, tag)
			return nil, err
		}
		out = append(out, []component.Value{h, mount.guest})
	}
	return out, nil
}

type filesystemEncoding struct {
	fileType func(uint32) component.Value
	stat     func(fs.FileInfo) component.Value
	preview3 bool
}

type filesystemBindings struct {
	getDirectories, openAt, getType, getFlags, stat, statAt, hash, hashAt component.HostFunc
}

func (s *filesystemState) reserveOpenDescriptor(tag uint32) (uint32, uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if uint32(len(s.descs)) >= s.limits.MaxDescriptors || s.nextDesc == math.MaxUint32 {
		return 0, 0, hostFS.EMFILE
	}
	rep := s.nextDesc
	handle, err := s.resources.TryNewOwn(tag, rep)
	if err != nil {
		return 0, 0, hostFS.EMFILE
	}
	s.nextDesc++
	if s.descs == nil {
		s.descs = make(map[uint32]*descriptorNode)
	}
	s.descs[rep] = nil
	return rep, handle, nil
}

func commonFilesystemBindings(s *filesystemState, tag uint32, encoding filesystemEncoding) filesystemBindings {
	getDirectories := func(context.Context, []component.Value) ([]component.Value, error) {
		out, err := s.getDirectoriesWithTag(s.resources, tag)
		if err != nil {
			return nil, err
		}
		return []component.Value{out}, nil
	}
	openAt := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		n, err := s.desc(args[0].(uint32))
		if err != nil {
			return nil, err
		}
		if !n.isDir {
			return fsFailure(hostFS.ENOTDIR), nil
		}
		openFlags, descFlags := args[3].(uint32), args[4].(uint32)
		const (
			openDirectory   = 1 << 1
			fileOnlyOpen    = 1 | 1<<2 | 1<<3 // create, exclusive, truncate
			mutateDirectory = 1 << 5
		)
		baseFlags := n.flags
		mountFlags := s.mounts[n.mount].flags
		if encoding.preview3 {
			if descFlags&3 == 0 {
				descFlags |= mountFlags & 1
			}
			if openFlags&(1|1<<3) != 0 {
				descFlags |= 2
			}
			baseFlags = n.flags&mutateDirectory | mountFlags&3
		} else if n.flags&mutateDirectory != 0 {
			// A directory can authorize writable descendants through
			// mutate-directory even when it cannot be opened for write.
			baseFlags |= mountFlags & 2
		}
		if e := validateChildFlags(baseFlags, descFlags, openFlags); e != nil {
			return fsFailure(e), nil
		}
		if !encoding.preview3 && openFlags&openDirectory != 0 && openFlags&fileOnlyOpen != 0 {
			return fsFailure(hostFS.EINVAL), nil
		}
		readable, writable := descFlags&1 != 0, descFlags&2 != 0
		flags := hostFS.O_RDONLY
		if readable && writable {
			flags = hostFS.O_RDWR
		} else if writable {
			flags = hostFS.O_WRONLY
		}
		if openFlags&openDirectory != 0 {
			flags = hostFS.O_RDONLY | hostFS.O_DIRECTORY
			writable = false
		}
		if openFlags&1 != 0 {
			flags |= hostFS.O_CREAT
		}
		if openFlags&(1<<2) != 0 {
			flags |= hostFS.O_EXCL
		}
		if openFlags&(1<<3) != 0 && writable {
			flags |= hostFS.O_TRUNC
		}
		if descFlags&(2|1<<5) != 0 {
			flags |= hostFS.O_WRITE_ATTRIBUTES
		}
		// Reserve before opening so a handle limit cannot create or truncate
		// the file for a call that will fail.
		rep, handle, err := s.reserveOpenDescriptor(tag)
		if err != nil {
			return fsFailure(err), nil
		}
		installed := false
		defer func() {
			if !installed {
				_, _ = s.resources.TakeOwn(tag, handle)
				_ = s.closeDescriptor(ctx, rep)
			}
		}()
		f, err := openUnderPathFlags(n.file, args[2].(string), flags, 0o644, args[1].(uint32))
		if err != nil {
			return fsFailure(err), nil
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return fsFailure(err), nil
		}
		isDir := info.IsDir()
		if !encoding.preview3 {
			if isDir && descFlags&2 != 0 {
				f.Close()
				return fsFailure(hostFS.EISDIR), nil
			}
			if !isDir {
				descFlags &^= mutateDirectory
			}
		}
		node := &descriptorNode{file: f, mount: n.mount, flags: descFlags, isDir: isDir}
		if !node.isDir {
			node.append, err = appendTargetForNewFile(f, info, appendTargetForFile)
			if err != nil {
				return fsFailure(err), nil
			}
		}
		s.mu.Lock()
		s.descs[rep] = node
		s.mu.Unlock()
		installed = true
		return ok(handle), nil
	}
	getType := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		i, e := n.file.Stat()
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(encoding.fileType(descriptorKind(i))), nil
	}
	getFlags := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		flags := n.flags
		if encoding.preview3 && n.isDir {
			flags &^= 2
		}
		return ok(flags), nil
	}
	stat := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		i, e := statFile(n.file)
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(encoding.stat(i)), nil
	}
	statAt := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if !n.isDir {
			return fsFailure(hostFS.ENOTDIR), nil
		}
		i, e := statUnderPathFlags(n.file, args[2].(string), args[1].(uint32))
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(encoding.stat(i)), nil
	}
	hash := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		i, e := statFile(n.file)
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(metadataHash(i)), nil
	}
	hashAt := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if !n.isDir {
			return fsFailure(hostFS.ENOTDIR), nil
		}
		i, e := statUnderPathFlags(n.file, args[2].(string), args[1].(uint32))
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(metadataHash(i)), nil
	}
	return filesystemBindings{getDirectories, openAt, getType, getFlags, stat, statAt, hash, hashAt}
}

func (s *filesystemState) closeDescriptor(_ context.Context, rep uint32) error {
	s.mu.Lock()
	node := s.descs[rep]
	delete(s.descs, rep)
	s.mu.Unlock()
	if node != nil {
		return node.file.Close()
	}
	return nil
}

type filesystemOperations struct {
	createDirectoryAt, unlinkFileAt, removeDirectoryAt, renameAt component.HostFunc
	syncFile, syncData, advise, setSize, setTimes, setTimesAt    component.HostFunc
	linkAt, readlinkAt, symlinkAt, isSame                        component.HostFunc
}

func commonFilesystemOperations(s *filesystemState, preview3 bool) filesystemOperations {
	createDirectoryAt := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if n.flags&(1<<5) == 0 {
			return fsFailure(hostFS.EROFS), nil
		}
		if preview3 && args[1].(string) == "." {
			return fsFailure(hostFS.EEXIST), nil
		}
		p, name, e := parentUnder(n.file, args[1].(string))
		if e != nil {
			return fsFailure(e), nil
		}
		defer p.Close()
		e = hostFS.Mkdirat(int(p.Fd()), name, 0o755)
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(nil), nil
	}
	removeAt := func(dir bool) component.HostFunc {
		return func(_ context.Context, args []component.Value) ([]component.Value, error) {
			n, e := s.desc(args[0].(uint32))
			if e != nil {
				return nil, e
			}
			if n.flags&(1<<5) == 0 {
				return fsFailure(hostFS.EROFS), nil
			}
			if preview3 && dir && args[1].(string) == "." {
				return fsFailure(hostFS.EINVAL), nil
			}
			p, name, e := parentUnderRaw(n.file, args[1].(string))
			if e != nil {
				return fsFailure(e), nil
			}
			defer p.Close()
			flags := 0
			if dir {
				flags = hostFS.AT_REMOVEDIR
				if preview3 && strings.HasSuffix(name, "/") {
					name = strings.TrimRight(name, "/")
					if info, err := statUnderPathFlags(p, name, 0); err == nil && info.Mode()&os.ModeSymlink != 0 {
						return fsFailure(hostFS.EPERM), nil
					}
				}
			}
			e = platformUnlinkAt(p, name, flags)
			if e != nil {
				return fsFailure(e), nil
			}
			return ok(nil), nil
		}
	}
	renameAt := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		a, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		b, e := s.desc(args[2].(uint32))
		if e != nil {
			return nil, e
		}
		if a.flags&(1<<5) == 0 || b.flags&(1<<5) == 0 {
			return fsFailure(hostFS.EROFS), nil
		}
		if a.mount != b.mount {
			return fsFailure(hostFS.EXDEV), nil
		}
		if preview3 && (args[1].(string) == "." || args[3].(string) == ".") {
			return fsFailure(hostFS.EINVAL), nil
		}
		ap, an, e := parentUnderRaw(a.file, args[1].(string))
		if e != nil {
			return fsFailure(e), nil
		}
		defer ap.Close()
		bp, bn, e := parentUnderRaw(b.file, args[3].(string))
		if e != nil {
			return fsFailure(e), nil
		}
		defer bp.Close()
		e = platformRenameAt(ap, an, bp, bn)
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(nil), nil
	}
	syncFile := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if e = syncDescriptor(n, false); e != nil {
			return fsFailure(e), nil
		}
		return ok(nil), nil
	}
	syncData := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if e = syncDescriptor(n, true); e != nil {
			return fsFailure(e), nil
		}
		return ok(nil), nil
	}
	advise := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, err := s.desc(args[0].(uint32))
		if err != nil {
			return nil, err
		}
		if n.isDir {
			return fsFailure(hostFS.EBADF), nil
		}
		offset, length := args[1].(uint64), args[2].(uint64)
		if offset > math.MaxInt64 || length > math.MaxInt64-offset {
			return fsFailure(hostFS.EFBIG), nil
		}
		if err := adviseFile(n.file, int64(offset), int64(length), args[3].(uint32)); err != nil {
			return fsFailure(err), nil
		}
		return ok(nil), nil
	}
	setSize := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if n.flags&2 == 0 {
			if preview3 {
				return fsFailure(hostFS.EBADF), nil
			}
			return fsFailure(hostFS.EROFS), nil
		}
		size, e := checkedOffset(args[1].(uint64))
		if preview3 && e != nil {
			return fsFailure(hostFS.EFBIG), nil
		}
		if e == nil {
			e = fileio.Truncate(n.file, size)
		}
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(nil), nil
	}
	setTimes := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if n.flags&2 == 0 {
			if preview3 {
				return fsFailure(hostFS.EACCES), nil
			}
			return fsFailure(hostFS.EROFS), nil
		}
		e = setDescriptorTimes(n.file, args[1], args[2], s.wall)
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(nil), nil
	}
	setTimesAt := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if e = requireDirectoryMutation(n); e != nil {
			return fsFailure(e), nil
		}
		e = setTimesUnderPathFlags(n.file, args[2].(string), args[1].(uint32), args[3], args[4], s.wall)
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(nil), nil
	}
	linkAt := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		a, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		b, e := s.desc(args[3].(uint32))
		if e != nil {
			return nil, e
		}
		if e = requireDirectoryMutation(b); e != nil {
			return fsFailure(e), nil
		}
		if a.mount != b.mount {
			return fsFailure(hostFS.EXDEV), nil
		}
		e = linkUnder(a.file, args[2].(string), args[1].(uint32), b.file, args[4].(string))
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(nil), nil
	}
	readlinkAt := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		target, e := readlinkUnder(n.file, args[1].(string))
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(target), nil
	}
	symlinkAt := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if e = requireDirectoryMutation(n); e != nil {
			return fsFailure(e), nil
		}
		e = symlinkUnder(n.file, args[1].(string), args[2].(string))
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(nil), nil
	}
	isSame := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		a, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		b, e := s.desc(args[1].(uint32))
		if e != nil {
			return nil, e
		}
		ai, e := a.file.Stat()
		if e != nil {
			return nil, e
		}
		bi, e := b.file.Stat()
		if e != nil {
			return nil, e
		}
		return []component.Value{os.SameFile(ai, bi)}, nil
	}

	return filesystemOperations{
		createDirectoryAt: createDirectoryAt, unlinkFileAt: removeAt(false), removeDirectoryAt: removeAt(true), renameAt: renameAt,
		syncFile: syncFile, syncData: syncData, advise: advise, setSize: setSize, setTimes: setTimes, setTimesAt: setTimesAt,
		linkAt: linkAt, readlinkAt: readlinkAt, symlinkAt: symlinkAt, isSame: isSame,
	}
}

func filesystemOptions(s *filesystemState) []component.Option {
	common := commonFilesystemBindings(s, descriptorResource, filesystemEncoding{
		fileType: func(kind uint32) component.Value { return kind },
		stat:     statValue,
	})
	ops := commonFilesystemOperations(s, false)
	filesystemErrorCode := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 1 || s.ioState == nil {
			return []component.Value{nil}, nil
		}
		rep, ok := args[0].(uint32)
		if !ok {
			return nil, fmt.Errorf("filesystem-error-code: invalid error resource")
		}
		s.ioState.mu.Lock()
		value, exists := s.ioState.errors[rep]
		s.ioState.mu.Unlock()
		if !exists {
			return []component.Value{nil}, nil
		}
		return []component.Value{fsError(value.err)}, nil
	}
	readViaStream := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if n.flags&1 == 0 {
			return fsFailure(hostFS.EBADF), nil
		}
		f, e := dupFile(n.file)
		if e != nil {
			return fsFailure(e), nil
		}
		offset, e := checkedOffset(args[1].(uint64))
		if e != nil {
			f.Close()
			return fsFailure(e), nil
		}
		handle, addErr := s.addOwnedStream(inputStreamResource, &fileStream{file: f, pos: offset, position: &n.position, read: true})
		if addErr != nil {
			return fsFailure(addErr), nil
		}
		return ok(handle), nil
	}
	writeViaStream := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if n.flags&2 == 0 {
			return fsFailure(hostFS.EBADF), nil
		}
		f, e := dupFile(n.file)
		if e != nil {
			return fsFailure(e), nil
		}
		offset, e := checkedOffset(args[1].(uint64))
		if e != nil {
			f.Close()
			return fsFailure(e), nil
		}
		handle, addErr := s.addOwnedStream(outputStreamResource, &fileStream{file: f, pos: offset, position: &n.position})
		if addErr != nil {
			return fsFailure(addErr), nil
		}
		return ok(handle), nil
	}
	appendViaStream := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if n.flags&2 == 0 {
			return fsFailure(hostFS.EBADF), nil
		}
		f, e := dupFile(n.file)
		if e != nil {
			return fsFailure(e), nil
		}
		handle, addErr := s.addOwnedStream(outputStreamResource, &fileStream{file: f, position: &n.position, append: n.append})
		if addErr != nil {
			return fsFailure(addErr), nil
		}
		return ok(handle), nil
	}
	readDirectory := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		rep, _, err := s.openDirectoryStream(n)
		if err != nil {
			return fsFailure(err), nil
		}
		handle, err := s.resources.TryNewOwn(directoryStreamResource, rep)
		if err != nil {
			_ = s.dropDirectoryStream(rep)
			return fsFailure(hostFS.EMFILE), nil
		}
		return ok(handle), nil
	}
	readDirectoryEntry := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		s.mu.Lock()
		d := s.dirs[args[0].(uint32)]
		s.mu.Unlock()
		if d == nil {
			return nil, fmt.Errorf("unknown directory stream")
		}
		return d.readEntry(s.limits.MaxDirectoryEntryBytes), nil
	}
	directRead := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if n.flags&1 == 0 {
			return fsFailure(hostFS.EBADF), nil
		}
		length := args[1].(uint64)
		if length > s.limits.ioLimit() {
			length = s.limits.ioLimit()
		}
		offset, e := checkedOffset(args[2].(uint64))
		if e != nil {
			return fsFailure(e), nil
		}
		buf := make([]byte, int(length))
		got, readErr := n.position.ReadAt(n.file, buf, offset)
		eof := errors.Is(readErr, io.EOF)
		if readErr != nil && !eof {
			return fsFailure(readErr), nil
		}
		return ok([]component.Value{buf[:got], eof}), nil
	}
	directWrite := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		n, e := s.desc(args[0].(uint32))
		if e != nil {
			return nil, e
		}
		if n.flags&2 == 0 {
			return fsFailure(hostFS.EROFS), nil
		}
		buf, e := bytesValue(args[1])
		if e != nil {
			return nil, e
		}
		offset, e := checkedOffset(args[2].(uint64))
		if e != nil {
			return fsFailure(e), nil
		}
		got, e := n.position.WriteAt(n.file, buf, offset)
		if e == nil && got != len(buf) {
			e = io.ErrShortWrite
		}
		if e != nil {
			return fsFailure(e), nil
		}
		return ok(uint64(got)), nil
	}

	return []component.Option{
		component.WithResourceTag(ifaceFilesystem, "descriptor", descriptorResource),
		component.WithResourceTag(ifaceFilesystem, "directory-entry-stream", directoryStreamResource),
		component.WithHostResourceDtor(descriptorResource, s.closeDescriptor),
		component.WithHostResourceDtor(directoryStreamResource, func(_ context.Context, rep uint32) error {
			return s.dropDirectoryStream(rep)
		}),
		custom(ifacePreopens, "get-directories", common.getDirectories, func(t *component.TypeTable) component.FuncDesc {
			return t.Func(nil, t.List(t.Tuple(t.Own(descriptorResource), component.Prim("string"))))
		}),
		custom(ifaceFilesystem, "filesystem-error-code", filesystemErrorCode, filesystemErrorCodeDesc),
		custom(ifaceFilesystem, "[method]descriptor.open-at", common.openAt, openAtDesc),
		custom(ifaceFilesystem, "[method]descriptor.get-type", common.getType, getTypeDesc),
		custom(ifaceFilesystem, "[method]descriptor.get-flags", common.getFlags, getFlagsDesc),
		custom(ifaceFilesystem, "[method]descriptor.stat", common.stat, statDesc),
		custom(ifaceFilesystem, "[method]descriptor.stat-at", common.statAt, statAtDesc),
		custom(ifaceFilesystem, "[method]descriptor.metadata-hash", common.hash, metadataHashDesc),
		custom(ifaceFilesystem, "[method]descriptor.metadata-hash-at", common.hashAt, metadataHashAtDesc),
		custom(ifaceFilesystem, "[method]descriptor.read-via-stream", readViaStream, readViaStreamDesc),
		custom(ifaceFilesystem, "[method]descriptor.write-via-stream", writeViaStream, writeViaStreamDesc),
		custom(ifaceFilesystem, "[method]descriptor.append-via-stream", appendViaStream, appendViaStreamDesc),
		custom(ifaceFilesystem, "[method]descriptor.read-directory", readDirectory, readDirectoryDesc),
		custom(ifaceFilesystem, "[method]directory-entry-stream.read-directory-entry", readDirectoryEntry, readDirectoryEntryDesc),
		custom(ifaceFilesystem, "[method]descriptor.create-directory-at", ops.createDirectoryAt, pathMutationDesc),
		custom(ifaceFilesystem, "[method]descriptor.unlink-file-at", ops.unlinkFileAt, pathMutationDesc),
		custom(ifaceFilesystem, "[method]descriptor.remove-directory-at", ops.removeDirectoryAt, pathMutationDesc),
		custom(ifaceFilesystem, "[method]descriptor.rename-at", ops.renameAt, renameAtDesc),
		custom(ifaceFilesystem, "[method]descriptor.sync", ops.syncFile, syncDesc),
		custom(ifaceFilesystem, "[method]descriptor.sync-data", ops.syncData, syncDesc),
		custom(ifaceFilesystem, "[method]descriptor.advise", ops.advise, adviseDesc),
		custom(ifaceFilesystem, "[method]descriptor.set-size", ops.setSize, setSizeDesc),
		custom(ifaceFilesystem, "[method]descriptor.set-times", ops.setTimes, setTimesDesc),
		custom(ifaceFilesystem, "[method]descriptor.read", directRead, directReadDesc),
		component.WithByteListArguments(custom(ifaceFilesystem, "[method]descriptor.write", directWrite, directWriteDesc)),
		custom(ifaceFilesystem, "[method]descriptor.set-times-at", ops.setTimesAt, setTimesAtDesc),
		custom(ifaceFilesystem, "[method]descriptor.link-at", ops.linkAt, linkAtDesc),
		custom(ifaceFilesystem, "[method]descriptor.readlink-at", ops.readlinkAt, readlinkAtDesc),
		custom(ifaceFilesystem, "[method]descriptor.symlink-at", ops.symlinkAt, symlinkAtDesc),
		custom(ifaceFilesystem, "[method]descriptor.is-same-object", ops.isSame, isSameDesc),
	}
}

func (s *filesystemState) openDirectoryStream(node *descriptorNode) (uint32, *directoryStream, error) {
	if !node.isDir {
		return 0, nil, hostFS.ENOTDIR
	}
	file, err := newDirectoryStreamFile(node.file)
	if err != nil {
		return 0, nil, err
	}
	directory := &directoryStream{file: file}
	s.mu.Lock()
	defer s.mu.Unlock()
	if uint32(len(s.dirs)) >= s.limits.MaxDirectoryStreams || s.nextDir == math.MaxUint32 {
		_ = file.Close()
		return 0, nil, hostFS.EMFILE
	}
	rep := s.nextDir
	s.nextDir++
	if s.dirs == nil {
		s.dirs = make(map[uint32]*directoryStream)
	}
	s.dirs[rep] = directory
	return rep, directory, nil
}

func (s *filesystemState) dropDirectoryStream(rep uint32) error {
	s.mu.Lock()
	directory := s.dirs[rep]
	delete(s.dirs, rep)
	s.mu.Unlock()
	if directory == nil {
		return nil
	}
	return closeDirectoryStream(directory)
}

func (s *filesystemState) dropStream(rep uint32) error {
	s.mu.Lock()
	n := s.streams[rep]
	delete(s.streams, rep)
	s.mu.Unlock()
	if s.ioState != nil {
		s.ioState.mu.Lock()
		delete(s.ioState.outputs, rep)
		delete(s.ioState.permits, rep)
		delete(s.ioState.outputFailed, rep)
		s.ioState.mu.Unlock()
	}
	return n.close()
}

func (n *fileStream) close() error {
	if n == nil {
		return nil
	}
	if n.socket != nil {
		// The parent resource owns the connection. The stream owns one
		// direction, and may be dropped after that connection closes.
		if n.read {
			_ = n.socket.CloseRead()
		} else {
			_ = n.socket.CloseWrite()
		}
		return nil
	}
	if n.onDrop != nil {
		n.onDrop()
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.file.Close()
}

func errorCode(t *component.TypeTable) component.TypeRef {
	return t.Enum("access", "would-block", "already", "bad-descriptor", "busy", "deadlock", "quota", "exist", "file-too-large", "illegal-byte-sequence", "in-progress", "interrupted", "invalid", "io", "is-directory", "loop", "too-many-links", "message-size", "name-too-long", "no-device", "no-entry", "no-lock", "insufficient-memory", "insufficient-space", "not-directory", "not-empty", "not-recoverable", "unsupported", "no-tty", "no-such-device", "overflow", "not-permitted", "pipe", "read-only", "invalid-seek", "text-file-busy", "cross-device")
}
func descriptorType(t *component.TypeTable) component.TypeRef {
	return t.Enum("unknown", "block-device", "character-device", "directory", "fifo", "symbolic-link", "regular-file", "socket")
}
func descResult(t *component.TypeTable, ok component.TypeRef) component.TypeRef {
	return t.Result(ok, errorCode(t))
}
func filesystemErrorCodeDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(errorResource)}, t.Option(errorCode(t)))
}
func openAtDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), t.Flags("symlink-follow"), component.Prim("string"), t.Flags("create", "directory", "exclusive", "truncate"), t.Flags("read", "write", "file-integrity-sync", "data-integrity-sync", "requested-write-sync", "mutate-directory")}, descResult(t, t.Own(descriptorResource)))
}
func getTypeDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource)}, descResult(t, descriptorType(t)))
}
func getFlagsDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource)}, descResult(t, t.Flags("read", "write", "file-integrity-sync", "data-integrity-sync", "requested-write-sync", "mutate-directory")))
}
func statRecord(t *component.TypeTable) component.TypeRef {
	dt := t.Record("seconds", component.Prim("u64"), "nanoseconds", component.Prim("u32"))
	return t.Record("type", descriptorType(t), "link-count", component.Prim("u64"), "size", component.Prim("u64"), "data-access-timestamp", t.Option(dt), "data-modification-timestamp", t.Option(dt), "status-change-timestamp", t.Option(dt))
}
func statDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource)}, descResult(t, statRecord(t)))
}
func statAtDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), t.Flags("symlink-follow"), component.Prim("string")}, descResult(t, statRecord(t)))
}
func metadataHashType(t *component.TypeTable) component.TypeRef {
	return t.Record("lower", component.Prim("u64"), "upper", component.Prim("u64"))
}
func metadataHashDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource)}, descResult(t, metadataHashType(t)))
}
func metadataHashAtDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), t.Flags("symlink-follow"), component.Prim("string")}, descResult(t, metadataHashType(t)))
}
func readViaStreamDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), component.Prim("u64")}, descResult(t, t.Own(inputStreamResource)))
}
func writeViaStreamDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), component.Prim("u64")}, descResult(t, t.Own(outputStreamResource)))
}
func appendViaStreamDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource)}, descResult(t, t.Own(outputStreamResource)))
}
func readDirectoryDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource)}, descResult(t, t.Own(directoryStreamResource)))
}
func readDirectoryEntryDesc(t *component.TypeTable) component.FuncDesc {
	entry := t.Record("type", descriptorType(t), "name", component.Prim("string"))
	return t.Func([]component.TypeRef{t.Borrow(directoryStreamResource)}, descResult(t, t.Option(entry)))
}
func pathMutationDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), component.Prim("string")}, descResult(t, component.TypeRef{}))
}
func renameAtDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), component.Prim("string"), t.Borrow(descriptorResource), component.Prim("string")}, descResult(t, component.TypeRef{}))
}
func syncDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource)}, descResult(t, component.TypeRef{}))
}
func adviceType(t *component.TypeTable) component.TypeRef {
	return t.Enum("normal", "sequential", "random", "will-need", "dont-need", "no-reuse")
}
func adviseDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), component.Prim("u64"), component.Prim("u64"), adviceType(t)}, descResult(t, component.TypeRef{}))
}
func setSizeDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), component.Prim("u64")}, descResult(t, component.TypeRef{}))
}
func newTimestampType(t *component.TypeTable) component.TypeRef {
	dt := t.Record("seconds", component.Prim("u64"), "nanoseconds", component.Prim("u32"))
	return t.Variant(component.VariantCaseSpec{Name: "no-change"}, component.VariantCaseSpec{Name: "now"}, component.VariantCaseSpec{Name: "timestamp", Type: dt})
}
func setTimesDesc(t *component.TypeTable) component.FuncDesc {
	nt := newTimestampType(t)
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), nt, nt}, descResult(t, component.TypeRef{}))
}
func directReadDesc(t *component.TypeTable) component.FuncDesc {
	pair := t.Tuple(t.List(component.Prim("u8")), component.Prim("bool"))
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), component.Prim("u64"), component.Prim("u64")}, descResult(t, pair))
}
func directWriteDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), t.List(component.Prim("u8")), component.Prim("u64")}, descResult(t, component.Prim("u64")))
}
func setTimesAtDesc(t *component.TypeTable) component.FuncDesc {
	nt := newTimestampType(t)
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), t.Flags("symlink-follow"), component.Prim("string"), nt, nt}, descResult(t, component.TypeRef{}))
}
func linkAtDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), t.Flags("symlink-follow"), component.Prim("string"), t.Borrow(descriptorResource), component.Prim("string")}, descResult(t, component.TypeRef{}))
}
func readlinkAtDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), component.Prim("string")}, descResult(t, component.Prim("string")))
}
func symlinkAtDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), component.Prim("string"), component.Prim("string")}, descResult(t, component.TypeRef{}))
}
func isSameDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(descriptorResource), t.Borrow(descriptorResource)}, component.Prim("bool"))
}
