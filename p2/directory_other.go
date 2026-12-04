//go:build windows || (darwin && (go1.27 || tinygo))

package p2

type directoryReadState struct{}

func closeDirectoryStream(d *directoryStream) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.file.Close()
}
