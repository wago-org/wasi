// Package p2 implements the WASI Preview 2 command world for Wago's
// Component Model runtime.
package p2

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	component "github.com/wago-org/component-model"
	wago "github.com/wago-org/wago"
	wagoplugin "github.com/wago-org/wago/plugin"
	"github.com/wago-org/wago/plugin/command"
	"github.com/wago-org/wasi/internal/commandconfig"
	"github.com/wago-org/wasi/internal/wasiiface"
)

const (
	// ID is the canonical Preview 2 provider ID.
	ID = "github.com/wago-org/wasi/p2"

	outputStreamResource     uint32 = 1
	inputStreamResource      uint32 = 2
	errorResource            uint32 = 3
	descriptorResource       uint32 = 4
	pollableResource         uint32 = 5
	terminalInResource       uint32 = 6
	terminalOutResource      uint32 = 7
	networkResource          uint32 = 9
	tcpSocketResource        uint32 = 10
	udpSocketResource        uint32 = 11
	resolveStreamResource    uint32 = 12
	incomingDatagramResource uint32 = 13
	outgoingDatagramResource uint32 = 14

	stdoutRep uint32 = 1
	stderrRep uint32 = 2
	stdinRep  uint32 = 3
	maxIOSize        = 16 << 20
)

const (
	ifaceEnvironment = "wasi:cli/environment@0.2.0"
	ifaceExit        = "wasi:cli/exit@0.2.0"
	ifaceStdin       = "wasi:cli/stdin@0.2.0"
	ifaceStdout      = "wasi:cli/stdout@0.2.0"
	ifaceStderr      = "wasi:cli/stderr@0.2.0"
	ifaceStreams     = "wasi:io/streams@0.2.0"
	ifacePoll        = "wasi:io/poll@0.2.0"
	ifacePreopens    = "wasi:filesystem/preopens@0.2.0"
	ifaceFilesystem  = "wasi:filesystem/types@0.2.0"
	ifaceRandom      = "wasi:random/random@0.2.0"
	ifaceInsecure    = "wasi:random/insecure@0.2.0"
	ifaceSeed        = "wasi:random/insecure-seed@0.2.0"
	ifaceMonoClock   = "wasi:clocks/monotonic-clock@0.2.0"
	ifaceWallClock   = "wasi:clocks/wall-clock@0.2.0"
)

// Config supplies one command component's ambient Preview 2 values. Filesystem
// access is limited to explicitly configured preopens.
type Config struct {
	Stdin          InputStream
	Stdout, Stderr OutputStream
	// Args is the complete argument vector, including argv[0].
	Args, Env []string
	// InitialCWD is an optional guest path interpreted by the guest.
	InitialCWD string
	WallClock  func() time.Time
	// Timezone is the location presented through wasi:clocks/timezone.
	Timezone *time.Location
	Random   io.Reader
	// LookupIP enables DNS resolution. A nil callback denies all lookups.
	LookupIP func(context.Context, string) ([]netip.Addr, error)
	// SocketPolicy selectively grants TCP and UDP access. Nil denies guest sockets.
	SocketPolicy SocketPolicy
	// HTTPTransport enables outbound HTTP. A nil transport denies requests.
	HTTPTransport http.RoundTripper
	// Mounts is the rights-aware preopen configuration. No rights are implied.
	// GuestPath and HostPath must be clean absolute paths.
	Mounts []Preopen
	Limits Limits
	// filesystem is populated transactionally by Run and remains private so
	// callers cannot bypass preopen validation.
	filesystem  *filesystemState
	httpCapture func(*httpHost)
}

// Limits bounds host resources owned by one component instance.
type Limits struct {
	MaxDescriptors      uint32 `json:"maxDescriptors,omitempty"`
	MaxStreams          uint32 `json:"maxStreams,omitempty"`
	MaxErrors           uint32 `json:"maxErrors,omitempty"`
	MaxDirectoryStreams uint32 `json:"maxDirectoryStreams,omitempty"`
	// Sockets share this budget with live resolution streams in Preview 2
	// and in-flight DNS requests in Preview 3.
	MaxNetworkHandles       uint32 `json:"maxNetworkHandles,omitempty"`
	MaxPollables            uint32 `json:"maxPollables,omitempty"`
	MaxPollInputs           uint32 `json:"maxPollInputs,omitempty"`
	MaxDirectoryEntryBytes  uint64 `json:"maxDirectoryEntryBytes,omitempty"`
	MaxAggregateBufferBytes uint64 `json:"maxAggregateBufferBytes,omitempty"`
}

func (l Limits) normalized() Limits {
	if l.MaxDescriptors == 0 {
		l.MaxDescriptors = 256
	}
	if l.MaxStreams == 0 {
		l.MaxStreams = 256
	}
	if l.MaxErrors == 0 {
		l.MaxErrors = 256
	}
	if l.MaxDirectoryStreams == 0 {
		l.MaxDirectoryStreams = 64
	}
	if l.MaxNetworkHandles == 0 {
		l.MaxNetworkHandles = 256
	}
	if l.MaxPollables == 0 {
		l.MaxPollables = 1024
	}
	if l.MaxPollInputs == 0 {
		l.MaxPollInputs = 1024
	}
	if l.MaxDirectoryEntryBytes == 0 {
		l.MaxDirectoryEntryBytes = 1 << 20
	}
	if l.MaxAggregateBufferBytes == 0 {
		l.MaxAggregateBufferBytes = 16 << 20
	}
	return l
}
func (l Limits) ioLimit() uint64 {
	l = l.normalized()
	if l.MaxAggregateBufferBytes < maxIOSize {
		return l.MaxAggregateBufferBytes
	}
	return maxIOSize
}

// Preopen grants explicit filesystem rights beneath one host directory.
type Preopen struct {
	GuestPath       string `json:"guest"`
	HostPath        string `json:"host"`
	Read            bool   `json:"read"`
	Write           bool   `json:"write"`
	MutateDirectory bool   `json:"mutateDirectory"`
}

// Service runs a wasi:cli/command component with the provider's reviewed
// configuration.
type Service interface {
	Run(context.Context, []byte) error
}

// Contract is the typed Preview 2 command runner published by Provider.
var Contract = wagoplugin.NewContract[Service](ID+"/command", 1)

// ExitError reports a wasi:cli/exit request or an error result from run.
type ExitError struct{ Code uint32 }

func (e *ExitError) Error() string {
	return fmt.Sprintf("wasi p2: command exited with status %d", e.Code)
}

// Definition returns fresh immutable metadata for the Preview 2 provider.
func Definition() wago.PluginDefinition {
	return wago.PluginDefinition{
		ID:          ID,
		Name:        "WASI Preview 2",
		Version:     "0.4.0",
		Description: "Experimental WASI 0.2 command host with fail-closed networking.",
		Stability:   wago.Experimental,
		Compatibility: wago.Compatibility{
			Engines:   map[string]string{"wago": ">=0.1.0", "go": ">=1.22"},
			Platforms: []string{"darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64", "windows/arm64"},
		},
		Provenance: wago.PluginProvenance{
			Homepage:   "https://github.com/wago-org/wasi",
			Repository: "https://github.com/wago-org/wasi",
			License:    "Apache-2.0",
			Authors:    []string{"The Wago authors"},
		},
		Requires: []wago.PluginRequirement{
			{ID: component.PluginID, Version: "^0.2.0"},
		},
		Authorities: []wago.AuthorityRequest{{
			Name:   wago.AuthorityHostArgumentsRead,
			Mode:   wago.AuthorityRequired,
			Reason: "expose this runtime's immutable argv through wasi:cli/environment",
		}},
		ConfigSchema: configSchema(),
		Provides:     []wago.ContractSpec{Contract.Spec(), command.Contract.Spec()},
		Consumes: []wago.ContractRequirement{{
			ID: component.Contract.ID(), Major: component.Contract.Major(), Mode: wago.ContractRequired,
		}},
	}
}

type pluginConfig = commandconfig.Config[Preopen, Limits]

func configSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"stdin":{"type":"string","enum":["inherit","eof"]},"stdout":{"type":"string","enum":["inherit","discard"]},"stderr":{"type":"string","enum":["inherit","discard"]},"env":{"type":"array","maxItems":4096,"items":{"type":"string","minLength":2,"maxLength":32768,"pattern":"^[^=\\u0000]+=[^\\u0000]*$"}},"mounts":{"type":"array","maxItems":64,"items":{"type":"object","additionalProperties":false,"required":["guest","host"],"properties":{"guest":{"type":"string","pattern":"^/(?:[^/\\u0000]+(?:/[^/\\u0000]+)*)?$","maxLength":4096},"host":{"type":"string","minLength":1,"maxLength":4096},"read":{"type":"boolean"},"write":{"type":"boolean"},"mutateDirectory":{"type":"boolean"}}}},"limits":{"type":"object","additionalProperties":false,"properties":{"maxDescriptors":{"type":"integer","minimum":1,"maximum":65536},"maxStreams":{"type":"integer","minimum":1,"maximum":65536},"maxErrors":{"type":"integer","minimum":1,"maximum":65536},"maxDirectoryStreams":{"type":"integer","minimum":1,"maximum":65536},"maxNetworkHandles":{"type":"integer","minimum":1,"maximum":65536},"maxPollables":{"type":"integer","minimum":1,"maximum":65536},"maxPollInputs":{"type":"integer","minimum":1,"maximum":65536},"maxDirectoryEntryBytes":{"type":"integer","minimum":1,"maximum":16777216},"maxAggregateBufferBytes":{"type":"integer","minimum":1,"maximum":16777216}}}}}`)
}

type providerPlugin struct {
	components *wagoplugin.Ref[component.Service]
	arguments  *wago.GuestArgumentsAccess
	cfg        Config
}

// Provider returns the side-effect-free Preview 2 catalog entry.
func Provider() wago.PluginProvider {
	return wago.PluginProvider{
		Definition:     Definition(),
		New:            func() wago.Plugin { return new(providerPlugin) },
		ValidateConfig: validateConfig,
	}
}

const maxConfigBytes = 256 << 10

func validateConfig(raw json.RawMessage) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if len(raw) > maxConfigBytes {
		return fmt.Errorf("wasi p2: config exceeds %d bytes", maxConfigBytes)
	}
	if !utf8.Valid(raw) {
		return fmt.Errorf("wasi p2: config is not valid UTF-8")
	}
	if err := validateSurrogateEscapes(raw); err != nil {
		return err
	}
	if err := validateConfigShape(raw); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var cfg pluginConfig
	if err := dec.Decode(&cfg); err != nil {
		return fmt.Errorf("wasi p2: config: %w", err)
	}
	if cfg.Stdin != nil && *cfg.Stdin != "inherit" && *cfg.Stdin != "eof" ||
		cfg.Stdout != nil && *cfg.Stdout != "inherit" && *cfg.Stdout != "discard" ||
		cfg.Stderr != nil && *cfg.Stderr != "inherit" && *cfg.Stderr != "discard" {
		return fmt.Errorf("wasi p2: invalid stream configuration")
	}
	if cfg.Mounts != nil {
		if err := validateMounts(*cfg.Mounts); err != nil {
			return err
		}
	}
	if cfg.Env != nil {
		if len(*cfg.Env) > 4096 {
			return fmt.Errorf("wasi p2: env has more than 4096 entries")
		}
		for i, entry := range *cfg.Env {
			key, _, found := strings.Cut(entry, "=")
			if !found || key == "" || utf8.RuneCountInString(entry) > 32768 || strings.IndexByte(entry, 0) >= 0 {
				return fmt.Errorf("wasi p2: invalid env entry %d", i)
			}
		}
	}
	if cfg.Limits != nil {
		if err := validateLimits(*cfg.Limits); err != nil {
			return err
		}
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("wasi p2: config has a trailing JSON value")
	}
	return nil
}

// encoding/json replaces unmatched UTF-16 surrogate escapes with U+FFFD.
// Reject them so a reviewed config string is not changed while decoding.
func validateSurrogateEscapes(raw []byte) error {
	inString := false
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '"':
			inString = !inString
		case '\\':
			if !inString || i+1 >= len(raw) {
				continue
			}
			if raw[i+1] != 'u' {
				i++ // Escaped quote or backslash cannot change string state.
				continue
			}
			first, ok := jsonEscapeCodeUnit(raw, i)
			if !ok {
				continue // The JSON decoder reports malformed escapes.
			}
			if first >= 0xd800 && first <= 0xdbff {
				second, valid := jsonEscapeCodeUnit(raw, i+6)
				if !valid || second < 0xdc00 || second > 0xdfff {
					return fmt.Errorf("wasi p2: unpaired JSON surrogate escape")
				}
				i += 11
			} else {
				if first >= 0xdc00 && first <= 0xdfff {
					return fmt.Errorf("wasi p2: unpaired JSON surrogate escape")
				}
				i += 5
			}
		}
	}
	return nil
}

func jsonEscapeCodeUnit(raw []byte, at int) (uint16, bool) {
	if at+6 > len(raw) || raw[at] != '\\' || raw[at+1] != 'u' {
		return 0, false
	}
	var value uint16
	for _, digit := range raw[at+2 : at+6] {
		value <<= 4
		switch {
		case digit >= '0' && digit <= '9':
			value |= uint16(digit - '0')
		case digit >= 'a' && digit <= 'f':
			value |= uint16(digit-'a') + 10
		case digit >= 'A' && digit <= 'F':
			value |= uint16(digit-'A') + 10
		default:
			return 0, false
		}
	}
	return value, true
}

func validateConfigShape(raw json.RawMessage) error {
	if err := rejectDuplicateConfigKeys(raw); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("wasi p2: config: %w", err)
	}
	if fields == nil {
		return fmt.Errorf("wasi p2: config must be an object")
	}
	for name, value := range fields {
		switch name {
		case "stdin", "stdout", "stderr", "env", "mounts", "limits":
		default:
			return fmt.Errorf("wasi p2: unknown config field %q", name)
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("wasi p2: %s must not be null", name)
		}
	}
	if value, ok := fields["mounts"]; ok {
		var mounts []map[string]json.RawMessage
		if err := json.Unmarshal(value, &mounts); err != nil {
			return fmt.Errorf("wasi p2: mounts: %w", err)
		}
		for i, mount := range mounts {
			if mount == nil {
				return fmt.Errorf("wasi p2: mounts[%d] must be an object", i)
			}
			for _, name := range []string{"guest", "host"} {
				if _, ok := mount[name]; !ok {
					return fmt.Errorf("wasi p2: mounts[%d].%s is required", i, name)
				}
			}
			for name, value := range mount {
				switch name {
				case "guest", "host", "read", "write", "mutateDirectory":
				default:
					return fmt.Errorf("wasi p2: unknown mounts[%d] field %q", i, name)
				}
				if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
					return fmt.Errorf("wasi p2: mounts[%d].%s must not be null", i, name)
				}
			}
		}
	}
	if value, ok := fields["limits"]; ok {
		var limits map[string]json.RawMessage
		if err := json.Unmarshal(value, &limits); err != nil {
			return fmt.Errorf("wasi p2: limits: %w", err)
		}
		for name, rawLimit := range limits {
			switch name {
			case "maxDescriptors", "maxStreams", "maxErrors", "maxDirectoryStreams", "maxNetworkHandles", "maxPollables", "maxPollInputs", "maxDirectoryEntryBytes", "maxAggregateBufferBytes":
			default:
				return fmt.Errorf("wasi p2: unknown limits field %q", name)
			}
			limit := bytes.TrimSpace(rawLimit)
			if bytes.Equal(limit, []byte("null")) || bytes.Equal(limit, []byte("0")) {
				return fmt.Errorf("wasi p2: limits.%s must be positive", name)
			}
		}
	}
	return nil
}

// JSON unmarshalling keeps the last occurrence of an object key. Reject
// duplicates before decoding so the reviewed configuration has one meaning.
func rejectDuplicateConfigKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var scan func() error
	scan = func() error {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		switch token {
		case json.Delim('{'):
			seen := make(map[string]struct{})
			for dec.More() {
				keyToken, err := dec.Token()
				if err != nil {
					return err
				}
				key := keyToken.(string)
				if _, exists := seen[key]; exists {
					return fmt.Errorf("wasi p2: duplicate config key %q", key)
				}
				seen[key] = struct{}{}
				if err := scan(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case json.Delim('['):
			for dec.More() {
				if err := scan(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	return scan()
}

func (p *providerPlugin) Register(reg *wago.Registrar) error {
	var raw pluginConfig
	if err := reg.Config(&raw); err != nil {
		return err
	}
	var err error
	p.components, err = wagoplugin.Require(reg, component.Contract)
	if err != nil {
		return err
	}
	p.arguments, err = reg.GuestArguments()
	if err != nil {
		return err
	}
	stdin, stdout, stderr := raw.IO()
	p.cfg = Config{Stdin: newInput(stdin), Stdout: newOutput(stdout), Stderr: newOutput(stderr)}
	if raw.Env != nil {
		p.cfg.Env = append([]string(nil), (*raw.Env)...)
	}
	if raw.Mounts != nil {
		p.cfg.Mounts = append([]Preopen(nil), (*raw.Mounts)...)
	}
	if raw.Limits != nil {
		p.cfg.Limits = *raw.Limits
	}
	if err := wagoplugin.Provide(reg, Contract, Service(p)); err != nil {
		return err
	}
	return wagoplugin.Provide(reg, command.Contract, command.Runner(p))
}

func (*providerPlugin) Matches(wasm []byte) (bool, error) {
	name, err := runExport(wasm)
	return name != "", err
}

func runExport(wasm []byte) (string, error) {
	exports, err := component.InterfaceExports(wasm)
	if err != nil {
		return "", err
	}
	var selected string
	for _, export := range exports {
		if wasiiface.Matches(export.Interface, "wasi:cli/run@0.2") &&
			(selected == "" || export.Name < selected) {
			selected = export.Name
		}
	}
	return selected, nil
}

func (p *providerPlugin) RunCommand(ctx context.Context, wasm []byte) (uint32, error) {
	err := p.Run(ctx, wasm)
	var exit *ExitError
	if errors.As(err, &exit) {
		return exit.Code, nil
	}
	return 0, err
}

func validateLimits(l Limits) error {
	values := []struct {
		name  string
		value uint64
		max   uint64
	}{{"MaxDescriptors", uint64(l.MaxDescriptors), 65536}, {"MaxStreams", uint64(l.MaxStreams), 65536}, {"MaxErrors", uint64(l.MaxErrors), 65536}, {"MaxDirectoryStreams", uint64(l.MaxDirectoryStreams), 65536}, {"MaxNetworkHandles", uint64(l.MaxNetworkHandles), 65536}, {"MaxPollables", uint64(l.MaxPollables), 65536}, {"MaxPollInputs", uint64(l.MaxPollInputs), 65536}, {"MaxDirectoryEntryBytes", l.MaxDirectoryEntryBytes, 16 << 20}, {"MaxAggregateBufferBytes", l.MaxAggregateBufferBytes, 16 << 20}}
	for _, v := range values {
		if v.value > v.max {
			return fmt.Errorf("wasi p2: %s exceeds %d", v.name, v.max)
		}
	}
	return nil
}

func (p *providerPlugin) Run(ctx context.Context, wasm []byte) error {
	args, err := p.arguments.Args()
	if err != nil {
		return err
	}
	cfg := p.cfg
	cfg.Args = append([]string(nil), args...)
	return p.components.With(func(components component.Service) error { return Run(ctx, components, wasm, cfg) })
}

// Run instantiates and executes a wasi:cli/command through a Component Model
// service. For a different world, use WithInstance.
func Run(ctx context.Context, components component.Service, wasm []byte, cfg Config) error {
	return RunWithOptions(ctx, components, wasm, cfg)
}

// RunWithOptions runs a Preview 2 command with additional Component Model
// options, such as a shared compile cache or application-specific imports.
func RunWithOptions(ctx context.Context, components component.Service, wasm []byte, cfg Config, opts ...component.Option) error {
	command, err := runExport(wasm)
	if err != nil {
		return fmt.Errorf("wasi p2: read command exports: %w", err)
	}
	return RunExport(ctx, components, wasm, command, cfg, opts...)
}

// RunExport runs the run member of a known Preview 2 command export.
// Use it when the exported interface name has already been inspected.
func RunExport(ctx context.Context, components component.Service, wasm []byte, command string, cfg Config, opts ...component.Option) error {
	if command == "" {
		return fmt.Errorf("wasi p2: component does not export wasi:cli/run")
	}
	return WithInstance(ctx, components, wasm, cfg, func(in *component.Instance) error {
		return invokeRunExport(ctx, in, command)
	}, opts...)
}

func invokeRunExport(ctx context.Context, in *component.Instance, command string) error {
	results, err := in.CallExport(ctx, command, "run")
	if err != nil {
		var exit *ExitError
		if errors.As(err, &exit) && exit.Code == 0 {
			return nil
		}
		return err
	}
	if len(results) != 1 {
		return fmt.Errorf("wasi p2: run returned %d values, want 1", len(results))
	}
	rv, ok := results[0].(component.ResultValue)
	if !ok {
		return fmt.Errorf("wasi p2: run returned %T, want result", results[0])
	}
	if rv.IsErr {
		return &ExitError{Code: 1}
	}
	return nil
}

// WithInstance instantiates any component using Preview 2 interfaces and
// additional host imports. The instance and its preopens are closed on return.
func WithInstance(ctx context.Context, components component.Service, wasm []byte, cfg Config, fn func(*component.Instance) error, opts ...component.Option) error {
	if components == nil {
		return fmt.Errorf("wasi p2: nil component service")
	}
	if err := validateLimits(cfg.Limits); err != nil {
		return err
	}
	if err := validateMounts(cfg.Mounts); err != nil {
		return err
	}
	filesystem, err := prepareFilesystem(cfg.Mounts, cfg.Limits)
	if err != nil {
		return err
	}
	defer filesystem.closeMounts()
	cfg.filesystem = filesystem
	return components.WithInstance(ctx, wasm, fn, append(instanceOptions(cfg, true), opts...)...)
}

func validateMounts(mounts []Preopen) error {
	if len(mounts) > 64 {
		return fmt.Errorf("wasi p2: mounts has %d entries, max 64", len(mounts))
	}
	seen := make(map[string]struct{}, len(mounts))
	for _, mount := range mounts {
		guest, host := mount.GuestPath, mount.HostPath
		if guest == "" || utf8.RuneCountInString(guest) > 4096 || !strings.HasPrefix(guest, "/") || path.Clean(guest) != guest || strings.ContainsRune(guest, 0) {
			return fmt.Errorf("wasi p2: invalid guest mount path %q", guest)
		}
		if host == "" || utf8.RuneCountInString(host) > 4096 || !filepath.IsAbs(host) || filepath.Clean(host) != host || strings.ContainsRune(host, 0) {
			return fmt.Errorf("wasi p2: mount %q requires a clean absolute host path", guest)
		}
		if _, ok := seen[mount.GuestPath]; ok {
			return fmt.Errorf("wasi p2: duplicate guest mount path %q", mount.GuestPath)
		}
		seen[mount.GuestPath] = struct{}{}
	}
	return nil
}

type hostState struct {
	mu             sync.Mutex
	stdinMu        sync.Mutex
	stdin          InputStream
	stdinProbe     [1]byte
	stdinBuffered  bool
	stdinReadError error
	stdout         OutputStream
	stderr         OutputStream
	resources      *component.HandleTable
	base           time.Time
	wall           func() time.Time
	errors         map[uint32]streamErrorValue
	nextError      uint32
	pollables      map[uint32]pollableValue
	nextPollable   uint32
	permits        map[uint32]uint64
	outputs        map[uint32]OutputStream
	outputFailed   map[uint32]bool
	networks       uint32
	limits         Limits
}

// Options returns Component Model host options for Preview 2 commands and
// outbound HTTP. The returned options can be reused across instances; each
// instantiation creates its own resource tables, quotas, and host state.
// Configured streams and other caller-supplied capabilities retain their identity.
// Interface patch versions are matched by the component runtime.
func Options(cfg Config) []component.Option {
	cfg.Args = append([]string(nil), cfg.Args...)
	cfg.Env = append([]string(nil), cfg.Env...)
	cfg.Mounts = append([]Preopen(nil), cfg.Mounts...)
	return []component.Option{component.WithOptionsFactory(func() []component.Option {
		return instanceOptions(cfg, false)
	})}
}

func instanceOptions(cfg Config, lazy bool) []component.Option {
	limits := cfg.Limits.normalized()
	stdin := cfg.Stdin
	if stdin == nil {
		stdin = newInput(nil)
	}
	stdout := cfg.Stdout
	if stdout == nil {
		stdout = newOutput(nil)
	}
	stdout = &pollSafeOutput{stream: stdout}
	stderr := cfg.Stderr
	if stderr == nil {
		stderr = newOutput(nil)
	}
	stderr = &pollSafeOutput{stream: stderr}
	wall := cfg.WallClock
	if wall == nil {
		wall = time.Now
	}
	random := cfg.Random
	if random == nil {
		random = crand.Reader
	}
	s := &hostState{
		stdin: stdin, stdout: stdout, stderr: stderr, base: time.Now(), wall: wall,
		nextError: 1, nextPollable: 1, limits: limits,
	}
	fs := cfg.filesystem
	if fs == nil {
		fs = newFilesystem(cfg.Mounts, limits)
	}
	fs.wall = wall
	fs.ioState = s

	getOutput := func(rep uint32) component.HostFunc {
		return func(context.Context, []component.Value) ([]component.Value, error) {
			if err := fs.reserveStandardStream(); err != nil {
				return nil, fmt.Errorf("wasi p2: standard stream quota exceeded: %w", err)
			}
			return []component.Value{rep}, nil
		}
	}
	getStdin := func(context.Context, []component.Value) ([]component.Value, error) {
		if err := fs.reserveStandardStream(); err != nil {
			return nil, fmt.Errorf("wasi p2: standard stream quota exceeded: %w", err)
		}
		return []component.Value{stdinRep}, nil
	}
	getArgs := func(context.Context, []component.Value) ([]component.Value, error) {
		out := make([]component.Value, 0, len(cfg.Args))
		for _, arg := range cfg.Args {
			out = append(out, arg)
		}
		return []component.Value{out}, nil
	}
	getEnv := func(context.Context, []component.Value) ([]component.Value, error) {
		out := make([]component.Value, 0, len(cfg.Env))
		for _, entry := range cfg.Env {
			if k, v, ok := strings.Cut(entry, "="); ok {
				out = append(out, []component.Value{k, v})
			}
		}
		return []component.Value{out}, nil
	}
	initialCWD := func(context.Context, []component.Value) ([]component.Value, error) {
		if cfg.InitialCWD == "" {
			return []component.Value{nil}, nil
		}
		return []component.Value{cfg.InitialCWD}, nil
	}
	errorDebug := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		rep, err := repArg(args)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		value, ok := s.errors[rep]
		s.mu.Unlock()
		if !ok {
			return nil, fmt.Errorf("wasi:io/error: unknown error rep %d", rep)
		}
		return []component.Value{value.err.Error()}, nil
	}
	exit := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 1 {
			return nil, fmt.Errorf("wasi:cli/exit.exit: expected 1 argument")
		}
		rv, ok := args[0].(component.ResultValue)
		if !ok {
			return nil, fmt.Errorf("wasi:cli/exit.exit: expected result, got %T", args[0])
		}
		if rv.IsErr {
			return nil, &ExitError{Code: 1}
		}
		return nil, &ExitError{Code: 0}
	}
	exitWithCode := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		return nil, &ExitError{Code: args[0].(uint32)}
	}
	writer := func(rep uint32) (OutputStream, error) {
		switch rep {
		case stdoutRep:
			return s.stdout, nil
		case stderrRep:
			return s.stderr, nil
		}
		if out := s.fileOutput(fs, rep); out != nil {
			return out, nil
		}
		return nil, fmt.Errorf("wasi:io/streams: unknown output-stream rep %d", rep)
	}
	checkWrite := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 1 {
			return nil, fmt.Errorf("output-stream.check-write: expected self")
		}
		rep, ok := args[0].(uint32)
		if !ok {
			return nil, fmt.Errorf("output-stream.check-write: self is %T", args[0])
		}
		w, err := writer(rep)
		if err != nil {
			return nil, err
		}
		if s.outputClosed(rep) {
			return s.streamFailure(io.EOF)
		}
		permit, err := s.probeWritePermit(rep, w)
		if err != nil {
			return s.outputFailure(rep, err)
		}
		return []component.Value{component.ResultValue{Payload: permit}}, nil
	}
	write := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 2 {
			return nil, fmt.Errorf("output-stream.write: expected self and contents")
		}
		rep, ok := args[0].(uint32)
		if !ok {
			return nil, fmt.Errorf("output-stream.write: self is %T", args[0])
		}
		buf, err := bytesValue(args[1])
		if err != nil {
			return nil, err
		}
		w, err := writer(rep)
		if err != nil {
			return nil, err
		}
		if err := s.consumeWritePermit(rep, uint64(len(buf))); err != nil {
			return nil, err
		}
		if s.outputClosed(rep) {
			return s.streamFailure(io.EOF)
		}
		if err := w.TryWrite(buf); err != nil {
			return s.outputFailure(rep, err)
		}
		return []component.Value{component.ResultValue{}}, nil
	}
	flushWriter := func(rep uint32) error {
		w, err := writer(rep)
		if err != nil {
			return err
		}
		return w.BeginFlush()
	}
	blockingWriteAndFlush := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 2 {
			return nil, fmt.Errorf("output-stream.blocking-write-and-flush: expected self and contents")
		}
		rep, ok := args[0].(uint32)
		if !ok {
			return nil, fmt.Errorf("output-stream.blocking-write-and-flush: invalid self")
		}
		buf, err := bytesValue(args[1])
		if err != nil {
			return nil, err
		}
		if len(buf) > 4096 {
			return nil, fmt.Errorf("output-stream.blocking-write-and-flush: contents exceed 4096 bytes")
		}
		w, err := writer(rep)
		if err != nil {
			return nil, err
		}
		retryDelay := time.Millisecond
		for len(buf) > 0 {
			if values, err := s.waitWritable(ctx, rep, w); values != nil || err != nil {
				return values, err
			}
			values, err := checkWrite(ctx, []component.Value{rep})
			if err != nil {
				return nil, err
			}
			rv := values[0].(component.ResultValue)
			if rv.IsErr {
				return values, nil
			}
			permit := rv.Payload.(uint64)
			if permit == 0 {
				if err := waitTransientStreamRetry(ctx, &retryDelay); err != nil {
					return nil, err
				}
				continue
			}
			retryDelay = time.Millisecond
			n := len(buf)
			if uint64(n) > permit {
				n = int(permit)
			}
			values, err = write(ctx, []component.Value{rep, buf[:n]})
			if err != nil {
				return nil, err
			}
			if values[0].(component.ResultValue).IsErr {
				return values, nil
			}
			buf = buf[n:]
		}
		if values, err := s.waitWritable(ctx, rep, w); values != nil || err != nil {
			return values, err
		}
		if err := w.BeginFlush(); err != nil {
			return s.outputFailure(rep, err)
		}
		if values, err := s.waitWritable(ctx, rep, w); values != nil || err != nil {
			return values, err
		}
		if _, err := s.probeWritePermit(rep, w); err != nil {
			return s.outputFailure(rep, err)
		}
		return []component.Value{component.ResultValue{}}, nil
	}
	flush := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 1 {
			return nil, fmt.Errorf("output-stream.blocking-flush: expected self")
		}
		rep, ok := args[0].(uint32)
		if !ok {
			return nil, fmt.Errorf("output-stream.blocking-flush: self is %T", args[0])
		}
		if s.outputClosed(rep) {
			return s.streamFailure(io.EOF)
		}
		if err := flushWriter(rep); err != nil {
			return s.outputFailure(rep, err)
		}
		return []component.Value{component.ResultValue{}}, nil
	}
	blockingFlush := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 1 {
			return nil, fmt.Errorf("output-stream.blocking-flush: expected self")
		}
		rep := args[0].(uint32)
		w, err := writer(rep)
		if err != nil {
			return nil, err
		}
		if values, err := s.waitWritable(ctx, rep, w); values != nil || err != nil {
			return values, err
		}
		if err := w.BeginFlush(); err != nil {
			return s.outputFailure(rep, err)
		}
		if values, err := s.waitWritable(ctx, rep, w); values != nil || err != nil {
			return values, err
		}
		if _, err := s.probeWritePermit(rep, w); err != nil {
			return s.outputFailure(rep, err)
		}
		return []component.Value{component.ResultValue{}}, nil
	}
	read := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 2 {
			return nil, fmt.Errorf("input-stream.read: expected self and len")
		}
		rep, ok := args[0].(uint32)
		if !ok {
			return nil, fmt.Errorf("input-stream.read: unknown self")
		}
		n, ok := args[1].(uint64)
		if !ok {
			return nil, fmt.Errorf("input-stream.read: len is %T", args[1])
		}
		if n > limits.ioLimit() {
			n = limits.ioLimit()
		}
		if rep != stdinRep {
			values, err := fs.readStream(rep, n)
			if err != nil {
				return s.streamFailure(err)
			}
			return values, nil
		}
		s.stdinMu.Lock()
		if !s.stdinBuffered && errors.Is(s.stdinReadError, io.EOF) {
			s.stdinMu.Unlock()
			return s.streamFailure(io.EOF)
		}
		readCap := n
		if readCap > inputBufferSize {
			readCap = inputBufferSize
		}
		buf := make([]byte, int(readCap))
		got, err := s.readStdinLocked(buf)
		s.stdinMu.Unlock()
		if errors.Is(err, ErrWouldBlock) {
			return []component.Value{component.ResultValue{Payload: []byte{}}}, nil
		}
		if err != nil && got == 0 {
			return s.streamFailure(err)
		}
		return []component.Value{component.ResultValue{Payload: buf[:got]}}, nil
	}
	blockingRead := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) == 2 {
			if rep, ok := args[0].(uint32); ok && rep == stdinRep {
				retryDelay := time.Millisecond
				for {
					s.stdinMu.Lock()
					needWait := !s.stdinBuffered && s.stdinReadError == nil
					s.stdinMu.Unlock()
					var err error
					if needWait {
						err = s.stdin.WaitReadable(ctx)
						if err != nil && ctx.Err() == nil {
							s.stdinMu.Lock()
							if s.stdinReadError == nil {
								s.stdinReadError = io.EOF
							}
							s.stdinMu.Unlock()
						}
					}
					if err != nil {
						if canceled := ctx.Err(); canceled != nil {
							return nil, canceled
						}
						return s.streamFailure(err)
					}
					values, err := read(ctx, args)
					if err != nil || len(values) != 1 {
						return values, err
					}
					result := values[0].(component.ResultValue)
					length, valid := args[1].(uint64)
					if result.IsErr || (valid && length == 0) {
						return values, nil
					}
					buf, err := bytesValue(result.Payload)
					if err != nil {
						return nil, err
					}
					if len(buf) != 0 {
						return values, nil
					}
					// A competing reader may consume readiness before TryRead.
					// Bound repeated transient retries and preserve cancellation.
					timer := time.NewTimer(retryDelay)
					select {
					case <-timer.C:
					case <-ctx.Done():
						timer.Stop()
						return nil, ctx.Err()
					}
					if retryDelay < 50*time.Millisecond {
						retryDelay *= 2
						if retryDelay > 50*time.Millisecond {
							retryDelay = 50 * time.Millisecond
						}
					}
				}
			}
		}
		if len(args) == 2 {
			rep, repOK := args[0].(uint32)
			length, lengthOK := args[1].(uint64)
			if repOK && lengthOK && length != 0 {
				if input := fs.networkInput(rep); input != nil {
					if err := input.WaitReadable(ctx); err != nil {
						return nil, err
					}
				}
			}
		}
		return read(ctx, args)
	}
	skip := func(blocking bool) component.HostFunc {
		return func(ctx context.Context, args []component.Value) ([]component.Value, error) {
			var values []component.Value
			var err error
			if blocking {
				values, err = blockingRead(ctx, args)
			} else {
				values, err = read(ctx, args)
			}
			if err != nil || len(values) != 1 {
				return values, err
			}
			rv, ok := values[0].(component.ResultValue)
			if !ok || rv.IsErr {
				return values, nil
			}
			buf, err := bytesValue(rv.Payload)
			if err != nil {
				return nil, err
			}
			return []component.Value{component.ResultValue{Payload: uint64(len(buf))}}, nil
		}
	}
	writeZeroes := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 2 {
			return nil, fmt.Errorf("output-stream.write-zeroes: expected self and len")
		}
		n, ok := args[1].(uint64)
		if !ok || n > maxIOSize {
			return nil, fmt.Errorf("output-stream.write-zeroes: invalid len")
		}
		rep, ok := args[0].(uint32)
		if !ok {
			return nil, fmt.Errorf("output-stream.write: self is %T", args[0])
		}
		w, err := writer(rep)
		if err != nil {
			return nil, err
		}
		// Validate and consume the same one-shot permit as write before allocating
		// the scalar request's contents, including when the request is rejected.
		if err := s.consumeWritePermit(rep, n); err != nil {
			return nil, err
		}
		if s.outputClosed(rep) {
			return s.streamFailure(io.EOF)
		}
		if err := w.TryWrite(make([]byte, int(n))); err != nil {
			return s.outputFailure(rep, err)
		}
		return []component.Value{component.ResultValue{}}, nil
	}
	blockingWriteZeroes := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		if len(args) != 2 {
			return nil, fmt.Errorf("output-stream.blocking-write-zeroes-and-flush: expected self and len")
		}
		n, ok := args[1].(uint64)
		if !ok || n > 4096 {
			return nil, fmt.Errorf("output-stream.blocking-write-zeroes-and-flush: invalid len")
		}
		return blockingWriteAndFlush(ctx, []component.Value{args[0], make([]byte, int(n))})
	}
	splice := func(blocking bool) component.HostFunc {
		return func(ctx context.Context, args []component.Value) ([]component.Value, error) {
			if len(args) != 3 {
				return nil, fmt.Errorf("output-stream.splice: expected self, src, len")
			}
			outRep, ok := args[0].(uint32)
			if !ok {
				return nil, fmt.Errorf("output-stream.splice: invalid self")
			}
			n, ok := args[2].(uint64)
			if !ok {
				return nil, fmt.Errorf("output-stream.splice: invalid len")
			}
			var out OutputStream
			if blocking {
				var err error
				out, err = writer(outRep)
				if err != nil {
					return nil, err
				}
			}
			retryDelay := time.Millisecond
			for {
				if blocking {
					if values, err := s.waitWritable(ctx, outRep, out); values != nil || err != nil {
						return values, err
					}
				}
				check, err := checkWrite(ctx, []component.Value{outRep})
				if err != nil {
					return nil, err
				}
				cr := check[0].(component.ResultValue)
				if cr.IsErr {
					return check, nil
				}
				permit := cr.Payload.(uint64)
				if blocking && n > 0 && permit == 0 {
					if err := waitSpliceRetry(ctx, &retryDelay); err != nil {
						return nil, err
					}
					continue
				}
				readLen := n
				if readLen > permit {
					readLen = permit
				}
				if blocking {
					if srcRep, ok := args[1].(uint32); ok && srcRep == stdinRep {
						values, err := s.waitStdinReadable(ctx)
						if values != nil || err != nil {
							return values, err
						}
					} else if input := fs.networkInput(srcRep); input != nil && readLen > 0 {
						if err := input.WaitReadable(ctx); err != nil {
							return nil, err
						}
					}
				}
				got, err := read(ctx, []component.Value{args[1], readLen})
				if err != nil {
					return nil, err
				}
				rr := got[0].(component.ResultValue)
				if rr.IsErr {
					return got, nil
				}
				buf, err := bytesValue(rr.Payload)
				if err != nil {
					return nil, err
				}
				if blocking && n > 0 && len(buf) == 0 {
					if err := waitSpliceRetry(ctx, &retryDelay); err != nil {
						return nil, err
					}
					continue
				}
				written, err := write(ctx, []component.Value{outRep, buf})
				if err != nil {
					return nil, err
				}
				wr := written[0].(component.ResultValue)
				if wr.IsErr {
					return written, nil
				}
				return []component.Value{component.ResultValue{Payload: uint64(len(buf))}}, nil
			}
		}
	}
	getRandom := func(name string) component.HostFunc {
		return func(_ context.Context, args []component.Value) ([]component.Value, error) {
			if len(args) != 1 {
				return nil, fmt.Errorf("%s: expected len", name)
			}
			n, ok := args[0].(uint64)
			if !ok {
				return nil, fmt.Errorf("%s: len is %T", name, args[0])
			}
			if n > limits.ioLimit() {
				return nil, fmt.Errorf("%s: length exceeds %d", name, limits.ioLimit())
			}
			b := make([]byte, int(n))
			if _, err := io.ReadFull(random, b); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			return []component.Value{b}, nil
		}
	}
	randU64 := func(name string) component.HostFunc {
		return func(context.Context, []component.Value) ([]component.Value, error) {
			var b [8]byte
			if _, err := io.ReadFull(random, b[:]); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			var v uint64
			for i := range b {
				v |= uint64(b[i]) << uint(8*i)
			}
			return []component.Value{v}, nil
		}
	}
	seed := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		a, e := randU64("insecure-seed")(ctx, args)
		if e != nil {
			return nil, e
		}
		b, e := randU64("insecure-seed")(ctx, args)
		if e != nil {
			return nil, e
		}
		return []component.Value{[]component.Value{a[0], b[0]}}, nil
	}

	opts := []component.Option{
		component.WithResourcesHook(func(t *component.HandleTable) { s.resources, fs.resources = t, t }),
		component.WithResourceTag(ifaceStreams, "output-stream", outputStreamResource),
		component.WithResourceTag(ifaceStreams, "input-stream", inputStreamResource),
		component.WithResourceTag("wasi:io/error@0.2.0", "error", errorResource),
		component.WithResourceTag(ifaceFilesystem, "descriptor", descriptorResource),
		component.WithResourceTag(ifacePoll, "pollable", pollableResource),
		component.WithHostResourceDtor(inputStreamResource, func(_ context.Context, rep uint32) error {
			if rep == stdinRep {
				fs.releaseStandardStream()
				return nil
			}
			return fs.dropStream(rep)
		}),
		component.WithHostResourceDtor(outputStreamResource, func(_ context.Context, rep uint32) error {
			if rep == stdoutRep || rep == stderrRep {
				fs.releaseStandardStream()
				return nil
			}
			return fs.dropStream(rep)
		}),
		component.WithHostResourceDtor(errorResource, func(_ context.Context, rep uint32) error {
			s.mu.Lock()
			delete(s.errors, rep)
			s.mu.Unlock()
			return nil
		}),
	}
	addOptions := func(prefix string, build func() []component.Option) {
		if lazy {
			opts = append(opts, component.WithInterfaceOptions(prefix, build))
		} else {
			opts = append(opts, build()...)
		}
	}
	addOptions("wasi:cli/", func() []component.Option {
		return []component.Option{
			custom(ifaceStdout, "get-stdout", getOutput(stdoutRep), func(t *component.TypeTable) component.FuncDesc { return t.Func(nil, t.Own(outputStreamResource)) }),
			custom(ifaceStderr, "get-stderr", getOutput(stderrRep), func(t *component.TypeTable) component.FuncDesc { return t.Func(nil, t.Own(outputStreamResource)) }),
			custom(ifaceStdin, "get-stdin", getStdin, func(t *component.TypeTable) component.FuncDesc { return t.Func(nil, t.Own(inputStreamResource)) }),
			custom(ifaceEnvironment, "get-arguments", getArgs, func(t *component.TypeTable) component.FuncDesc { return t.Func(nil, t.List(component.Prim("string"))) }),
			custom(ifaceExit, "exit", exit, func(t *component.TypeTable) component.FuncDesc {
				return t.Func([]component.TypeRef{t.Result(component.TypeRef{}, component.TypeRef{})}, component.TypeRef{})
			}),
			custom("wasi:cli/exit@0.2.12", "exit-with-code", exitWithCode, func(t *component.TypeTable) component.FuncDesc {
				return t.Func([]component.TypeRef{component.Prim("u8")}, component.TypeRef{})
			}),
			custom(ifaceEnvironment, "get-environment", getEnv, func(t *component.TypeTable) component.FuncDesc {
				return t.Func(nil, t.List(t.Tuple(component.Prim("string"), component.Prim("string"))))
			}),
			custom(ifaceEnvironment, "initial-cwd", initialCWD, func(t *component.TypeTable) component.FuncDesc {
				return t.Func(nil, t.Option(component.Prim("string")))
			}),
		}
	})
	addOptions("wasi:io/", func() []component.Option {
		return []component.Option{
			custom("wasi:io/error@0.2.0", "[method]error.to-debug-string", errorDebug, func(t *component.TypeTable) component.FuncDesc {
				return t.Func([]component.TypeRef{t.Borrow(errorResource)}, component.Prim("string"))
			}),
			custom(ifaceStreams, "[method]output-stream.check-write", checkWrite, checkWriteDesc),
			component.WithByteListArguments(custom(ifaceStreams, "[method]output-stream.write", write, writeDesc)),
			component.WithByteListArguments(custom(ifaceStreams, "[method]output-stream.blocking-write-and-flush", blockingWriteAndFlush, writeDesc)),
			custom(ifaceStreams, "[method]output-stream.blocking-flush", blockingFlush, flushDesc),
			custom(ifaceStreams, "[method]output-stream.flush", flush, flushDesc),
			custom(ifaceStreams, "[method]output-stream.write-zeroes", writeZeroes, writeZeroesDesc),
			custom(ifaceStreams, "[method]output-stream.blocking-write-zeroes-and-flush", blockingWriteZeroes, writeZeroesDesc),
			custom(ifaceStreams, "[method]output-stream.splice", splice(false), spliceDesc),
			custom(ifaceStreams, "[method]output-stream.blocking-splice", splice(true), spliceDesc),
			custom(ifaceStreams, "[method]input-stream.read", read, inputReadDesc),
			custom(ifaceStreams, "[method]input-stream.blocking-read", blockingRead, inputReadDesc),
			custom(ifaceStreams, "[method]input-stream.skip", skip(false), inputSkipDesc),
			custom(ifaceStreams, "[method]input-stream.blocking-skip", skip(true), inputSkipDesc),
		}
	})
	addOptions("wasi:random/", func() []component.Option {
		return []component.Option{
			custom(ifaceRandom, "get-random-bytes", getRandom("get-random-bytes"), bytesRandomDesc),
			custom(ifaceInsecure, "get-insecure-random-bytes", getRandom("get-insecure-random-bytes"), bytesRandomDesc),
			custom(ifaceRandom, "get-random-u64", randU64("get-random-u64"), u64Result),
			custom(ifaceInsecure, "get-insecure-random-u64", randU64("get-insecure-random-u64"), u64Result),
			custom(ifaceSeed, "insecure-seed", seed, func(t *component.TypeTable) component.FuncDesc {
				return t.Func(nil, t.Tuple(component.Prim("u64"), component.Prim("u64")))
			}),
		}
	})
	opts = append(opts, clockOptions(s, fs)...)
	opts = append(opts, component.WithMatchingInterfaceOptions(func(name string) bool {
		return wasiiface.Matches(name, "wasi:clocks/timezone@0.2")
	}, func() []component.Option {
		return timezoneOptions(cfg.Timezone)
	}))
	addOptions("wasi:filesystem/", func() []component.Option { return filesystemOptions(fs) })
	addOptions("wasi:sockets/", func() []component.Option { return socketOptions(s, fs, cfg.LookupIP, cfg.SocketPolicy) })
	if cfg.httpCapture != nil {
		host, imports := httpOptions(s, fs, cfg.HTTPTransport)
		cfg.httpCapture(host)
		opts = append(opts, imports...)
		opts = append(opts, host.serverOptions()...)
	} else {
		opts = append(opts, component.WithInterfaceOptions("wasi:http/", func() []component.Option {
			host, imports := httpOptions(s, fs, cfg.HTTPTransport)
			return append(imports, host.serverOptions()...)
		}))
	}
	addOptions("wasi:cli/terminal-", func() []component.Option {
		var stdinTTY, stdoutTTY, stderrTTY bool
		if input, ok := cfg.Stdin.(*asyncInput); ok {
			stdinTTY = commandconfig.Terminal(input.r)
		}
		if output, ok := cfg.Stdout.(*outputAdapter); ok {
			stdoutTTY = commandconfig.Terminal(output.w)
		}
		if output, ok := cfg.Stderr.(*outputAdapter); ok {
			stderrTTY = commandconfig.Terminal(output.w)
		}
		for _, stream := range []string{"stdin", "stdout", "stderr"} {
			recordSurface("wasi:cli/terminal-"+stream+"@0.2.0", "get-terminal-"+stream)
		}
		return commandconfig.TerminalOptions("@0.2.0", terminalInResource, terminalOutResource,
			limits.MaxStreams, stdinTTY, stdoutTTY, stderrTTY)
	})

	return opts
}

func waitTransientStreamRetry(ctx context.Context, delay *time.Duration) error {
	timer := time.NewTimer(*delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return ctx.Err()
	}
	if *delay < 50*time.Millisecond {
		*delay *= 2
		if *delay > 50*time.Millisecond {
			*delay = 50 * time.Millisecond
		}
	}
	return nil
}

type importSignatureKey struct{ iface, name string }

type importSignature struct {
	desc    component.FuncDesc
	resolve component.Resolver
}

// Preview 2 import types are fixed by WIT. Share their descriptors across
// instances while binding a fresh Go callback for each instance's state.
var importSignatures = struct {
	sync.RWMutex
	values map[importSignatureKey]importSignature
}{values: make(map[importSignatureKey]importSignature)}

func custom(iface, name string, fn component.HostFunc, build func(*component.TypeTable) component.FuncDesc) component.Option {
	recordSurface(iface, name)
	key := importSignatureKey{iface: iface, name: name}
	importSignatures.RLock()
	signature, ok := importSignatures.values[key]
	importSignatures.RUnlock()
	if !ok {
		t := component.NewTypeTable()
		desc := build(t)
		signature = importSignature{desc: desc, resolve: t.Resolver()}
		importSignatures.Lock()
		if existing, exists := importSignatures.values[key]; exists {
			signature = existing
		} else {
			importSignatures.values[key] = signature
		}
		importSignatures.Unlock()
	}
	return component.WithImportCustom(iface, name, fn, signature.desc, signature.resolve)
}

var surfaceRecorder atomic.Pointer[func(string, string)]

func recordSurface(iface, name string) {
	if record := surfaceRecorder.Load(); record != nil {
		(*record)(iface, name)
	}
}
func bytesRandomDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{component.Prim("u64")}, t.List(component.Prim("u8")))
}
func streamError(t *component.TypeTable) component.TypeRef {
	return t.Variant(component.VariantCaseSpec{Name: "last-operation-failed", Type: t.Own(errorResource)}, component.VariantCaseSpec{Name: "closed"})
}
func checkWriteDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(outputStreamResource)}, t.Result(component.Prim("u64"), streamError(t)))
}
func writeDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(outputStreamResource), t.List(component.Prim("u8"))}, t.Result(component.TypeRef{}, streamError(t)))
}
func flushDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(outputStreamResource)}, t.Result(component.TypeRef{}, streamError(t)))
}
func inputReadDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(inputStreamResource), component.Prim("u64")}, t.Result(t.List(component.Prim("u8")), streamError(t)))
}
func inputSkipDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(inputStreamResource), component.Prim("u64")}, t.Result(component.Prim("u64"), streamError(t)))
}
func writeZeroesDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(outputStreamResource), component.Prim("u64")}, t.Result(component.TypeRef{}, streamError(t)))
}
func spliceDesc(t *component.TypeTable) component.FuncDesc {
	return t.Func([]component.TypeRef{t.Borrow(outputStreamResource), t.Borrow(inputStreamResource), component.Prim("u64")}, t.Result(component.Prim("u64"), streamError(t)))
}
func waitSpliceRetry(ctx context.Context, delay *time.Duration) error {
	timer := time.NewTimer(*delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return ctx.Err()
	}
	if *delay < 50*time.Millisecond {
		*delay *= 2
		if *delay > 50*time.Millisecond {
			*delay = 50 * time.Millisecond
		}
	}
	return nil
}
func bytesValue(v component.Value) ([]byte, error) {
	if b, ok := v.([]byte); ok {
		return b, nil
	}
	xs, ok := v.([]component.Value)
	if !ok {
		return nil, fmt.Errorf("expected list<u8>, got %T", v)
	}
	b := make([]byte, len(xs))
	for i, x := range xs {
		u, ok := x.(uint32)
		if !ok {
			return nil, fmt.Errorf("list<u8>[%d] is %T", i, x)
		}
		b[i] = byte(u)
	}
	return b, nil
}
