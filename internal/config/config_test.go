package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const full = `
space: test
remote_dir: ~/work/shop
sync:
  ignore: [node_modules, build]
ports: [5432, 8080]
docker:
  - dir: backend
    profiles: [emails]
services:
  - name: api
    dir: backend
    run: ./gradlew bootRun
    port: 8080
    reload: [src, ../commons/src]
    env:
      SPRING_PROFILES_ACTIVE: local
  - name: web
    dir: frontend
    before: bun install
    run: bun run dev
    port: 3000
`

func TestParseFillsDefaultsAndKeepsServiceOrder(t *testing.T) {
	cfg, err := Parse([]byte(full), "/Users/someone/code/My Shop")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "space-test" {
		t.Errorf("host = %q, want space-test", cfg.Host)
	}
	if cfg.Name != "my-shop" {
		t.Errorf("name = %q, want my-shop (from the folder name)", cfg.Name)
	}
	if cfg.SessionName() != "space-my-shop" {
		t.Errorf("session = %q", cfg.SessionName())
	}
	if cfg.RemoteDir != "~/work/shop" {
		t.Errorf("remote_dir = %q", cfg.RemoteDir)
	}
	if !cfg.Sync.On() {
		t.Error("sync should be on unless switched off")
	}
	if got := []string{cfg.Services[0].Name, cfg.Services[1].Name}; !reflect.DeepEqual(got, []string{"api", "web"}) {
		t.Errorf("service order = %v", got)
	}
	if got, want := cfg.ForwardPorts(), []int{3000, 5432, 8080}; !reflect.DeepEqual(got, want) {
		t.Errorf("forward ports = %v, want %v (listed ports plus each service's, once each)", got, want)
	}
}

func TestMinimalFile(t *testing.T) {
	cfg, err := Parse([]byte("space: main\n"), "/home/dev/code/shop")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RemoteDir != "~/code/shop" || cfg.Name != "shop" {
		t.Errorf("defaults = %q %q", cfg.RemoteDir, cfg.Name)
	}
}

func TestSyncCanBeSwitchedOff(t *testing.T) {
	cfg, err := Parse([]byte("space: main\nsync:\n  enabled: false\n"), "/x/shop")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sync.On() {
		t.Error("sync should be off")
	}
}

func TestProblemsAreAllReportedTogether(t *testing.T) {
	bad := `
space: Not Valid
ports: [0]
services:
  - name: api
    run: ./run
    port: 8080
  - name: api
    run: ./run
  - name: worker
    dir: ../elsewhere
    port: 8080
  - name: Bad Name
    run: x
  - name: norun
`
	_, err := Parse([]byte(bad), "/x/shop")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{
		`space: "Not Valid"`,
		"ports: 0",
		`"api" is used twice`,
		"service worker: run is required",
		`dir "../elsewhere"`,
		"port 8080 is already used by service api",
		`"Bad Name"`,
		"service norun: run is required",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error is missing %q\n%s", want, err)
		}
	}
}

func TestMisspeltKeyIsRejected(t *testing.T) {
	_, err := Parse([]byte("space: main\nservcies: []\n"), "/x/shop")
	if err == nil || !strings.Contains(err.Error(), "servcies") {
		t.Fatalf("want an error naming the unknown key, got %v", err)
	}
}

func TestSpaceIsRequired(t *testing.T) {
	_, err := Parse([]byte("ports: [3000]\n"), "/x/shop")
	if err == nil || !strings.Contains(err.Error(), "space: required") {
		t.Fatalf("got %v", err)
	}
}

func TestEnvironmentChoosesTheSpace(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "space.yaml")
	if err := os.WriteFile(file, []byte("ports: [3000]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv(SpaceEnv, "")
	if _, err := Load(file); err == nil || !strings.Contains(err.Error(), SpaceEnv) {
		t.Fatalf("without a space anywhere, want an error naming %s, got %v", SpaceEnv, err)
	}

	t.Setenv(SpaceEnv, "ada")
	cfg, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Space != "ada" || cfg.Host != "space-ada" {
		t.Fatalf("got space %q host %q", cfg.Space, cfg.Host)
	}

	// The variable also wins over a space named in the file.
	if err := os.WriteFile(file, []byte("space: main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cfg, err = Load(file); err != nil || cfg.Host != "space-ada" {
		t.Fatalf("got %+v, %v", cfg, err)
	}
}

func TestFindWalksUpToTheNearestFile(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "space.yaml")
	if err := os.WriteFile(want, []byte("space: main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Find(deep)
	if err != nil {
		t.Fatal(err)
	}
	if resolve(t, got) != resolve(t, want) {
		t.Errorf("found %q, want %q", got, want)
	}
	if _, err := Find(t.TempDir()); err == nil {
		t.Error("expected an error where there is no space.yaml")
	}
}

func resolve(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}
