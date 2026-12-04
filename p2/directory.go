package p2

import (
	"errors"
	"io"
	"unicode/utf8"

	component "github.com/wago-org/component-model"
)

func (d *directoryStream) readEntry(maxNameBytes uint64) []component.Value {
	name, kind, readErr := d.nextEntry(maxNameBytes)
	if readErr != nil {
		if errors.Is(readErr, io.EOF) {
			return ok(nil)
		}
		return fsFailure(readErr)
	}
	return ok([]component.Value{kind, name})
}

func (d *directoryStream) nextEntry(maxNameBytes uint64) (string, uint32, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	name, kind, err := readDirectoryEntry(d, maxNameBytes)
	switch {
	case err != nil:
		return "", 0, err
	case name == "":
		return "", 0, io.EOF
	case uint64(len(name)) > maxNameBytes:
		return "", 0, hostFS.ENAMETOOLONG
	case !utf8.ValidString(name):
		return "", 0, hostFS.EILSEQ
	}
	return name, kind, nil
}
