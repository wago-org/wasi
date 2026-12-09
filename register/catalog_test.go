package register

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	component "github.com/wago-org/component-model"
	wago "github.com/wago-org/wago"
	wagoplugin "github.com/wago-org/wago/plugin"
	"github.com/wago-org/wago/plugin/command"
	"github.com/wago-org/wasi"
	"github.com/wago-org/wasi/p1"
	"github.com/wago-org/wasi/p2"
	"github.com/wago-org/wasi/p3"
)

type pluginFunc func(*wago.Registrar) error

func (f pluginFunc) Register(reg *wago.Registrar) error { return f(reg) }

type pingService interface{ Ping() string }
type pingImplementation struct{}

func (pingImplementation) Ping() string { return "pong" }

var pingContract = wagoplugin.NewContract[pingService]("example.com/wasi-test/ping", 1)

func selection(t *testing.T, provider wago.PluginProvider, config json.RawMessage) wago.PluginSelection {
	t.Helper()
	digest, err := wago.DefinitionDigest(provider.Definition)
	if err != nil {
		t.Fatalf("DefinitionDigest(%s): %v", provider.Definition.ID, err)
	}
	grants := make([]wago.AuthorityGrant, len(provider.Definition.Authorities))
	for i, request := range provider.Definition.Authorities {
		grants[i] = wago.AuthorityGrant{Name: request.Name, Scope: request.Scope}
	}
	dependencies := make(map[string]string, len(provider.Definition.Requires))
	for _, requirement := range provider.Definition.Requires {
		dependencies[requirement.ID] = requirement.Version
	}
	return wago.PluginSelection{
		ID: provider.Definition.ID, DefinitionDigest: digest, Direct: true,
		Dependencies: dependencies, Grants: grants, Config: config,
	}
}

func TestProvidersAreExplicitFreshAndCanonical(t *testing.T) {
	first, second := Providers(), Providers()
	want := []string{wasi.ID, p1.ID, p2.ID, p3.ID}
	if len(first) != len(want) || len(second) != len(want) {
		t.Fatalf("provider counts = %d, %d; want %d", len(first), len(second), len(want))
	}
	for i, id := range want {
		if first[i].Definition.ID != id {
			t.Fatalf("provider %d ID = %q, want %q", i, first[i].Definition.ID, id)
		}
	}
	first[0].Definition.ID = "mutated.example/plugin"
	if second[0].Definition.ID != wasi.ID {
		t.Fatal("Providers returned shared mutable definitions")
	}
}

func TestEachSnapshotLoadsWithExactAuthorities(t *testing.T) {
	for _, provider := range Providers() {
		provider := provider
		t.Run(provider.Definition.ID, func(t *testing.T) {
			if provider.Definition.ID == wasi.ID || provider.Definition.ID == p2.ID || provider.Definition.ID == p3.ID {
				t.Skip("bundle dependencies and Component Model providers are covered separately")
			}
			rt := wago.NewRuntime(wago.WithGuestArguments([]string{"guest", "one"}))
			defer rt.Close()
			set := wago.PluginSet{
				Providers:  []wago.PluginProvider{provider},
				Selections: []wago.PluginSelection{selection(t, provider, nil)},
			}
			if err := rt.LoadPlugins(context.Background(), set); err != nil {
				t.Fatalf("LoadPlugins: %v", err)
			}
			imports := rt.ProvidedImports()
			if len(imports) == 0 || imports[0].Module == "" {
				t.Fatalf("ProvidedImports = %#v", imports)
			}
			for _, spec := range imports {
				if spec.Module != wasi.Module {
					t.Fatalf("import %s module = %q", spec.Name, spec.Module)
				}
				if !spec.HasCapability || spec.Capability == "" {
					t.Fatalf("import %s has no guest capability", spec.Key())
				}
			}
		})
	}
}

func TestNarrowedHostScopeFailsClosed(t *testing.T) {
	provider := p1.Provider()
	sel := selection(t, provider, nil)
	for i := range sel.Grants {
		if sel.Grants[i].Name == wago.AuthorityHostImportDefine {
			sel.Grants[i].Scope.Modules = nil
		}
	}
	err := wago.NewRuntime().LoadPlugins(context.Background(), wago.PluginSet{
		Providers: []wago.PluginProvider{provider}, Selections: []wago.PluginSelection{sel},
	})
	if err == nil {
		t.Fatal("LoadPlugins with empty module scope succeeded")
	}
}

func TestRootBundlesAllProviders(t *testing.T) {
	definition := wasi.Definition()
	want := []wago.PluginRequirement{
		{ID: p1.ID, Version: "^0.4.0"},
		{ID: p2.ID, Version: "^0.4.0"},
		{ID: p3.ID, Version: "^0.4.0"},
	}
	if !reflect.DeepEqual(definition.Requires, want) {
		t.Fatalf("root requirements = %#v, want %#v", definition.Requires, want)
	}
	if len(definition.Authorities) != 0 || len(definition.ConfigSchema) != 0 {
		t.Fatalf("root owns runtime policy: authorities=%#v config=%s", definition.Authorities, definition.ConfigSchema)
	}
}

func TestCompleteBundleLoadsWithAllDependencies(t *testing.T) {
	providers := append([]wago.PluginProvider{component.Provider()}, Providers()...)
	selections := make([]wago.PluginSelection, 0, len(providers))
	for _, provider := range providers {
		sel := selection(t, provider, nil)
		if provider.Definition.ID == p2.ID || provider.Definition.ID == p3.ID {
			sel.Contracts = []wago.ContractBinding{{
				ID: component.Contract.ID(), Major: component.Contract.Major(), Providers: []string{component.PluginID},
			}}
		}
		selections = append(selections, sel)
	}
	const consumerID = "example.com/wasi-test/command"
	spec := command.Contract.Spec()
	definition := testDefinition(consumerID)
	definition.Consumes = []wago.ContractRequirement{{ID: spec.ID, Major: spec.Major, Mode: wago.ContractMany}}
	var runners *wagoplugin.ManyRef[command.Runner]
	consumer := wago.PluginProvider{
		Definition: definition,
		New: func() wago.Plugin {
			return pluginFunc(func(reg *wago.Registrar) error {
				var err error
				runners, err = wagoplugin.Many(reg, command.Contract)
				return err
			})
		},
	}
	consumerSelection := selection(t, consumer, nil)
	consumerSelection.Contracts = []wago.ContractBinding{{
		ID: spec.ID, Major: spec.Major, Providers: []string{p2.ID, p3.ID},
	}}
	providers = append(providers, consumer)
	selections = append(selections, consumerSelection)
	rt := wago.NewRuntime(wago.WithGuestArguments([]string{"guest"}))
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Errorf("Close(complete bundle): %v", err)
		}
	})
	if err := rt.LoadPlugins(context.Background(), wago.PluginSet{Providers: providers, Selections: selections}); err != nil {
		t.Fatalf("LoadPlugins(complete bundle): %v", err)
	}
	if got := len(rt.Plugins()); got != len(providers) {
		t.Fatalf("loaded plugins = %d, want %d", got, len(providers))
	}
	for _, path := range []string{"../p2/testdata/rust_smoke.component.wasm", "../p3/testdata/clock.wasm"} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			wasm, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			matches := 0
			err = runners.With(func(services []command.Runner) error {
				for _, runner := range services {
					match, err := runner.Matches(wasm)
					if err != nil {
						return err
					}
					if match {
						matches++
						code, err := runner.RunCommand(context.Background(), wasm)
						if err != nil {
							return err
						}
						if code != 0 {
							t.Errorf("command exit code = %d, want 0", code)
						}
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if matches != 1 {
				t.Errorf("matching command providers = %d, want 1", matches)
			}
		})
	}
}

func TestStrictConfigValidation(t *testing.T) {
	provider := p1.Provider()
	tests := []json.RawMessage{
		json.RawMessage(`null`),
		json.RawMessage(`{"stdout":null}`),
		json.RawMessage(`{"stdout":"file"}`),
		json.RawMessage(`{"unknown":true}`),
		json.RawMessage(`{"stdout":"inherit","stdout":"discard"}`),
		json.RawMessage(`{"preopens":{"/data":"/srv/data"}}`),
		json.RawMessage(`{"mounts":[{"guest":"/data","host":"/srv/a"},{"guest":"/data","host":"/srv/b"}]}`),
		json.RawMessage(`{"maxOpenFiles":2}`),
		json.RawMessage(`{"mounts":[{"guest":"/","host":"relative"}]}`),
		json.RawMessage(`{"env":["NO_EQUALS"]}`),
		json.RawMessage(`{"env":["KEY=` + strings.Repeat("x", 256<<10) + `"]}`),
		json.RawMessage([]byte{'{', '"', 'e', 'n', 'v', '"', ':', '[', '"', 0xff, '"', ']', '}'}),
	}
	for _, config := range tests {
		if err := provider.ValidateConfig(config); err == nil {
			t.Fatalf("ValidateConfig(%s) succeeded", config)
		}
	}
	valid, err := json.Marshal(map[string]any{
		"stdin": "eof", "stdout": "discard", "stderr": "discard", "env": []string{},
		"mounts":       []p1.Preopen{{GuestPath: "/data", HostPath: filepath.Clean(os.TempDir()), Read: true}},
		"maxOpenFiles": 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.ValidateConfig(valid); err != nil {
		t.Fatalf("valid config: %v", err)
	}
}

func TestMissingMountRollsBackPluginTransaction(t *testing.T) {
	provider := p1.Provider()
	missing := filepath.Join(t.TempDir(), "missing")
	config, err := json.Marshal(map[string]any{"mounts": []p1.Preopen{{GuestPath: "/data", HostPath: missing, Read: true}}})
	if err != nil {
		t.Fatal(err)
	}
	rt := wago.NewRuntime()
	err = rt.LoadPlugins(context.Background(), wago.PluginSet{
		Providers:  []wago.PluginProvider{provider},
		Selections: []wago.PluginSelection{selection(t, provider, config)},
	})
	if err == nil || !strings.Contains(err.Error(), "open preopen") {
		t.Fatalf("LoadPlugins with missing preopen = %v", err)
	}
	if got := rt.Plugins(); len(got) != 0 {
		t.Fatalf("startup rollback left plugins: %#v", got)
	}
	if got := rt.ProvidedImports(); len(got) != 0 {
		t.Fatalf("startup rollback left imports: %#v", got)
	}
}

func TestDefinitionsDoNotShareMutableMetadata(t *testing.T) {
	first, second := wasi.Definition(), wasi.Definition()
	first.Requires[0].ID = "mutated.example/plugin"
	first.Compatibility.Engines["wago"] = "never"
	if reflect.DeepEqual(first, second) || second.Requires[0].ID != p1.ID || second.Compatibility.Engines["wago"] != ">=0.1.0" {
		t.Fatal("Definition returned shared mutable metadata")
	}
}

func TestWASICoexistsWithPluginDependenciesAndContractCalls(t *testing.T) {
	const (
		producerID = "example.com/wasi-test/producer"
		consumerID = "example.com/wasi-test/consumer"
	)
	producerDefinition := testDefinition(producerID)
	producerDefinition.Provides = []wago.ContractSpec{pingContract.Spec()}
	consumerDefinition := testDefinition(consumerID)
	consumerDefinition.Requires = []wago.PluginRequirement{{ID: producerID, Version: "^1.0.0"}}
	consumerDefinition.Consumes = []wago.ContractRequirement{{
		ID: pingContract.ID(), Major: pingContract.Major(), Mode: wago.ContractRequired,
	}}

	producer := wago.PluginProvider{
		Definition: producerDefinition,
		New: func() wago.Plugin {
			return pluginFunc(func(reg *wago.Registrar) error {
				return wagoplugin.Provide(reg, pingContract, pingService(pingImplementation{}))
			})
		},
	}
	var got string
	consumer := wago.PluginProvider{
		Definition: consumerDefinition,
		New: func() wago.Plugin {
			return pluginFunc(func(reg *wago.Registrar) error {
				ref, err := wagoplugin.Require(reg, pingContract)
				if err != nil {
					return err
				}
				return reg.Lifecycle(wago.PluginLifecycle{Start: func(context.Context) error {
					return ref.With(func(service pingService) error {
						got = service.Ping()
						return nil
					})
				}})
			})
		},
	}
	wasiProvider := p1.Provider()
	consumerSelection := selection(t, consumer, nil)
	consumerSelection.Contracts = []wago.ContractBinding{{
		ID: pingContract.ID(), Major: pingContract.Major(), Providers: []string{producerID},
	}}
	rt := wago.NewRuntime()
	defer rt.Close()
	if err := rt.LoadPlugins(context.Background(), wago.PluginSet{
		Providers: []wago.PluginProvider{consumer, wasiProvider, producer},
		Selections: []wago.PluginSelection{
			consumerSelection,
			selection(t, wasiProvider, nil),
			selection(t, producer, nil),
		},
	}); err != nil {
		t.Fatalf("LoadPlugins: %v", err)
	}
	if got != "pong" {
		t.Fatalf("cross-plugin call = %q, want pong", got)
	}
	plugins := rt.Plugins()
	if len(plugins) != 3 {
		t.Fatalf("Plugins = %#v", plugins)
	}
	order := map[string]int{}
	for i, definition := range plugins {
		order[definition.ID] = i
	}
	if order[producerID] >= order[consumerID] {
		t.Fatalf("dependency activation order = %#v", order)
	}
}

func testDefinition(id string) wago.PluginDefinition {
	return wago.PluginDefinition{
		ID: id, Name: id, Version: "1.0.0", Description: "contract integration test",
		Stability:     wago.Experimental,
		Compatibility: wago.Compatibility{Engines: map[string]string{"wago": ">=0.1.0"}},
		Provenance: wago.PluginProvenance{
			Repository: "https://" + id, License: "Apache-2.0", Authors: []string{"WASI test"},
		},
	}
}
