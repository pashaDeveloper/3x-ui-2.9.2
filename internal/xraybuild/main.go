// Command xraybuild builds the pinned Xray core with WireGuard peer counters.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

//go:embed wireguard.go.txt
var peerCounters []byte

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./internal/xraybuild <output>")
		os.Exit(2)
	}
	if err := build(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func build(output string) error {
	const module = "github.com/xtls/xray-core"
	// Source of the same Xray release shipped by the panel (26.4.17).
	const version = "v1.260327.1-0.20260417230405-b4650360d6a0"
	moduleInfo, err := exec.Command("go", "mod", "download", "-json", module+"@"+version).CombinedOutput()
	if err != nil {
		return fmt.Errorf("download Xray module: %w: %s", err, moduleInfo)
	}
	var source struct{ Dir string }
	if err := json.Unmarshal(moduleInfo, &source); err != nil {
		return err
	}
	output, err = filepath.Abs(output)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "xray-wireguard-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	coreDir := filepath.Join(work, "core")
	if err := os.CopyFS(coreDir, os.DirFS(source.Dir)); err != nil {
		return err
	}
	wireguardDir := filepath.Join(coreDir, "proxy", "wireguard")
	serverPath := filepath.Join(wireguardDir, "server.go")
	server, err := os.ReadFile(serverPath)
	if err != nil {
		return err
	}
	for _, edit := range []struct{ old, replacement string }{
		{"type Server struct {", "type Server struct {\n\tpeerStats *wireGuardPeerStats"},
		{"\treturn server, nil", "\tserver.peerStats = startWireGuardPeerStats(v, tun, conf)\n\treturn server, nil"},
	} {
		if bytes.Count(server, []byte(edit.old)) != 1 {
			return fmt.Errorf("Xray WireGuard server changed near %q", edit.old)
		}
		server = bytes.Replace(server, []byte(edit.old), []byte(edit.replacement), 1)
	}
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"server.go", server},
		{"panel_peer_stats.go", peerCounters},
	} {
		path := filepath.Join(wireguardDir, file.name)
		if err := os.WriteFile(path, file.data, 0600); err != nil {
			return err
		}
	}
	command := exec.Command("go", "build", "-trimpath", "-o", output, "./main")
	command.Dir = coreDir
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	return command.Run()
}
