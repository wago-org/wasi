package winfs

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FileInfo contains the identity and timestamps read from the open handle.
type FileInfo struct {
	Device, Inode, Links  uint64
	Access, Write, Change time.Time
	name                  string
	size                  int64
	mode                  fs.FileMode
	attrs                 syscall.Win32FileAttributeData
}

func (info *FileInfo) Name() string       { return info.name }
func (info *FileInfo) Size() int64        { return info.size }
func (info *FileInfo) Mode() fs.FileMode  { return info.mode }
func (info *FileInfo) IsDir() bool        { return info.mode.IsDir() }
func (info *FileInfo) Sys() any           { return &info.attrs }
func (info *FileInfo) ModTime() time.Time { return info.Write }

type basicInfo struct {
	CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
	Attributes                                              uint32
	_                                                       uint32
}

func diskFileMode(attrs uint32) fs.FileMode {
	mode := fs.FileMode(0o666)
	if attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
		mode = 0o444
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		mode |= fs.ModeDir | 0o111
	}
	return mode
}

// Stat reads metadata directly from the pinned handle. For ordinary disk
// files it avoids os.File.Stat's separate file-type and reparse queries.
func Stat(f *os.File) (*FileInfo, error) {
	handle := windows.Handle(f.Fd())
	defer runtime.KeepAlive(f)
	var native windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &native); err != nil {
		return nil, err
	}

	name := filepath.Base(f.Name())
	size := int64(uint64(native.FileSizeHigh)<<32 | uint64(native.FileSizeLow))
	mode := diskFileMode(native.FileAttributes)
	if native.FileAttributes == 0 || native.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DEVICE) != 0 {
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		name, size, mode = info.Name(), info.Size(), info.Mode()
	}

	stat := &FileInfo{
		name:   name,
		size:   size,
		mode:   mode,
		Device: uint64(native.VolumeSerialNumber),
		Inode:  uint64(native.FileIndexHigh)<<32 | uint64(native.FileIndexLow),
		Links:  uint64(native.NumberOfLinks),
		Access: timeFromFiletime(syscall.Filetime(native.LastAccessTime)),
		Write:  timeFromFiletime(syscall.Filetime(native.LastWriteTime)),
		attrs: syscall.Win32FileAttributeData{
			FileAttributes: native.FileAttributes,
			CreationTime:   syscall.Filetime(native.CreationTime),
			LastAccessTime: syscall.Filetime(native.LastAccessTime),
			LastWriteTime:  syscall.Filetime(native.LastWriteTime),
			FileSizeHigh:   native.FileSizeHigh,
			FileSizeLow:    native.FileSizeLow,
		},
	}
	var basic basicInfo
	// ChangeTime is optional when the filesystem cannot report it.
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err == nil && basic.ChangeTime != 0 {
		stat.Change = timeFromTicks(uint64(basic.ChangeTime))
	}
	return stat, nil
}

func timeFromFiletime(value syscall.Filetime) time.Time {
	return timeFromTicks(uint64(value.HighDateTime)<<32 | uint64(value.LowDateTime))
}

func timeFromTicks(ticks uint64) time.Time {
	const ticksPerSecond = 10000000
	const unixEpoch = 11644473600
	return time.Unix(int64(ticks/ticksPerSecond)-unixEpoch, int64(ticks%ticksPerSecond)*100)
}
