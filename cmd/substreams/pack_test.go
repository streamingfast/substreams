package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	pbsubstreams "github.com/streamingfast/substreams/pb/sf/substreams/v1"
	"github.com/stretchr/testify/require"
)

func TestMarshalPackageIsDeterministic(t *testing.T) {
	networks := map[string]*pbsubstreams.NetworkParams{}
	for i := 0; i < 16; i++ {
		networks[fmt.Sprintf("network-%02d", i)] = &pbsubstreams.NetworkParams{
			InitialBlocks: map[string]uint64{"map_a": uint64(i), "map_b": uint64(i + 1)},
			Params:        map[string]string{"map_a": fmt.Sprintf("a=%d", i), "map_b": fmt.Sprintf("b=%d", i)},
		}
	}
	pkg := &pbsubstreams.Package{Networks: networks}

	first, err := marshalPackage(pkg)
	require.NoError(t, err)

	// Go randomizes map iteration, so plain proto.Marshal orders these 16 entries differently from one call
	// to the next.
	for i := 0; i < 20; i++ {
		again, err := marshalPackage(pkg)
		require.NoError(t, err)
		require.Equal(t, first, again, "marshal %d differs from the first", i+1)
	}
}

// TestPackManifestInProcess guards `substreams build` packing with the running code rather than another
// `substreams` binary found on PATH: an org-scoped package name only packs with a recent enough version.
func TestPackManifestInProcess(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mod.wasm"), []byte("\x00asm\x01\x00\x00\x00"), 0644))
	manifestPath := filepath.Join(dir, "substreams.yaml")
	require.NoError(t, os.WriteFile(manifestPath, []byte(`specVersion: v0.1.0
package:
  name: sf/uniswap-v4
  version: v0.2.0

binaries:
  default:
    type: wasm/rust-v1
    file: ./mod.wasm

modules:
  - name: map_a
    kind: map
    inputs:
      - source: sf.substreams.v1.Clock
    output:
      type: proto:sf.substreams.v1.Clock
`), 0644))

	require.NoError(t, packManifest(manifestPath, defaultPackOutputFile, dir, true))

	_, err := os.Stat(filepath.Join(dir, "sf-uniswap-v4-v0.2.0.spkg"))
	require.NoError(t, err)
}
