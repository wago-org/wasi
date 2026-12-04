//go:build windows

package p2

import (
	"io/fs"
	"math"
	"os"
	"runtime"
	"syscall"
	"time"

	"github.com/wago-org/wasi/internal/fileio"
	"github.com/wago-org/wasi/internal/winfs"
	"golang.org/x/sys/windows"
)

const metadataHandleFlag = 1 << 27
const metadataOpenFlags = metadataHandleFlag

func statFile(f *os.File) (fs.FileInfo, error) {
	info, err := winfs.Stat(f)
	if err != nil {
		return nil, err
	}
	return info, nil
}

func hostStat(info fs.FileInfo) (nlink uint64, atime, mtime, ctime time.Time, dev, ino uint64) {
	nlink = 1
	if native, ok := info.(*winfs.FileInfo); ok {
		return native.Links, native.Access, native.Write, native.Change, native.Device, native.Inode
	}
	mtime = info.ModTime()
	if st, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return nlink, filetimeTime(st.LastAccessTime), filetimeTime(st.LastWriteTime),
			ctime, 0, 0
	}
	return nlink, mtime, mtime, ctime, 0, 0
}

func setFileTimes(f *os.File, atime, mtime time.Time) error {
	return setFileTimeFields(f, &atime, &mtime)
}

// A nil FILETIME preserves the field in the kernel without reading and
// rewriting a timestamp that another handle could change in the meantime.
func setFileTimeFields(f *os.File, access, modification *time.Time) error {
	if access == nil && modification == nil {
		return nil
	}
	var at, mt windows.Filetime
	var accessTime, modificationTime *windows.Filetime
	if access != nil {
		var err error
		at, err = timeFiletime(*access)
		if err != nil {
			return err
		}
		accessTime = &at
	}
	if modification != nil {
		var err error
		mt, err = timeFiletime(*modification)
		if err != nil {
			return err
		}
		modificationTime = &mt
	}
	err := windows.SetFileTime(windows.Handle(f.Fd()), nil, accessTime, modificationTime)
	runtime.KeepAlive(f)
	return err
}

const filetimeEpochSeconds = 11644473600
const filetimeTicksPerSecond = 10000000

func timeFiletime(value time.Time) (windows.Filetime, error) {
	seconds := value.Unix()
	// Windows uses positive signed 64-bit ticks since 1601; zero and -1
	// are SetFileTime control values. Check before adding or multiplying.
	if seconds < -filetimeEpochSeconds || seconds > math.MaxInt64/filetimeTicksPerSecond-filetimeEpochSeconds {
		return windows.Filetime{}, hostFS.EOVERFLOW
	}
	ticks := uint64(seconds+filetimeEpochSeconds)*filetimeTicksPerSecond + uint64(value.Nanosecond()/100)
	if ticks == 0 || ticks > math.MaxInt64 {
		return windows.Filetime{}, hostFS.EOVERFLOW
	}
	return windows.Filetime{LowDateTime: uint32(ticks), HighDateTime: uint32(ticks >> 32)}, nil
}

func filetimeTime(value syscall.Filetime) time.Time {
	ticks := uint64(value.HighDateTime)<<32 | uint64(value.LowDateTime)
	return time.Unix(int64(ticks/filetimeTicksPerSecond)-filetimeEpochSeconds,
		int64(ticks%filetimeTicksPerSecond)*100)
}

func syncFileData(f *os.File) error { return fileio.Sync(f) }
