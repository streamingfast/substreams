package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/streamingfast/cli"
	"github.com/streamingfast/cli/sflags"
	"github.com/streamingfast/substreams/manifest"
	pbsubstreams "github.com/streamingfast/substreams/pb/sf/substreams/v1"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// defaultPackOutputFile is the default value of `pack --output-file`, also used by `build`.
const defaultPackOutputFile = "{manifestDir}/{spkgDefaultName}"

var packCmd = &cobra.Command{
	Use:   "pack [<manifest>]",
	Short: "Build an .spkg out of a .yaml manifest",
	Long: cli.Dedent(`
		Build an .spkg out of a .yaml manifest. The manifest is optional as it will try to find a file named
		'substreams.yaml' in current working directory if nothing entered. You may enter a directory that contains a
		'substreams.yaml' file in place of '<manifest_file>', or a link to a remote .spkg file, using urls gs://, http(s)://, ipfs://, etc.'.
		You can also use "-" to read the manifest from standard input.
	`),
	RunE:         runPack,
	Args:         cobra.RangeArgs(0, 1),
	SilenceUsage: true,
}

func init() {
	rootCmd.AddCommand(packCmd)
	packCmd.Flags().StringP("output-file", "o", defaultPackOutputFile, cli.FlagDescription(`
		Specifies output file where the generated "spkg" file will be written. You can use template directives when
		specifying the value of the flag. You can use "{manifestDir}" which resolves to manifest's
		directory. You can use "{spkgDefaultName}" which is the pre-computed default name in the form
		"<name>-<version>" where "<name>" is the manifest's "package.name" value ("_" and "/" values in the name
		are replaced by "-") and "<version>" is "package.version" value. You can use "{version}" which resolves
		to "package.version".
	`))
	//packCmd.Flags().StringArrayP("config", "c", []string{}, cli.FlagDescription(`path to a configuration file that contains overrides for the manifest`))
}

func runPack(cmd *cobra.Command, args []string) error {
	manifestPath := ""
	if len(args) == 1 {
		manifestPath = args[0]
	}

	// Kept for scripts that still invoke `substreams pack` from a custom build command; `substreams build`
	// itself packs in-process through packManifest.
	calledFromBuild := os.Getenv("__SUBSTREAMS_INTERNAL_BUILD_INVOCATION__") == "true"

	if !calledFromBuild {
		if manifestPath == "-" {
			fmt.Printf("🔧 Creating package from 'stdin'\n")
		} else if manifestPath != "" {
			fmt.Printf("🔧 Creating package from %s\n", manifestPath)
		} else {
			fmt.Printf("🔧 Creating package from substreams.yaml\n")
		}
	}

	originalOutputFile, _ := sflags.GetString(cmd, "output-file")
	workingDirectory, _ := os.Getwd()

	return packManifest(manifestPath, originalOutputFile, workingDirectory, calledFromBuild)
}

// packManifest reads the manifest at manifestPath and writes the resulting .spkg to outputFile (which may use
// the template directives of the `--output-file` flag). It is the single code path behind both `substreams pack`
// and the pack step of `substreams build`, so the latter never depends on another `substreams` binary found
// on PATH. The written path is displayed relative to displayDir. When calledFromBuild is set, the output is
// the terse form used inside the build log.
func packManifest(manifestPath, originalOutputFile, displayDir string, calledFromBuild bool) error {

	manifestReader, err := manifest.NewReader(manifestPath)
	if err != nil {
		return fmt.Errorf("manifest reader: %w", err)
	}

	pkgBundle, err := manifestReader.Read()
	if err != nil {
		return fmt.Errorf("reading manifest %q: %w", manifestPath, err)
	}

	if pkgBundle == nil {
		return fmt.Errorf("no package found")
	}

	// Validate proto output types
	if err := manifest.ValidateProtoOutputTypes(pkgBundle.Package); err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}

	var manifestDir string
	if manifestPath == "-" {
		// For stdin, use current working directory
		if wd, err := os.Getwd(); err == nil {
			manifestDir = wd
		} else {
			manifestDir = "."
		}
	} else {
		manifestDir = filepath.Dir(manifestPath)
		if manifestReader.IsRemotePackage(pkgBundle.ManifestPath) {
			manifestDir = "."

			if !manifestReader.IsLocalManifest() && !calledFromBuild {
				fmt.Printf("Re-packaging existing .spkg file...")
			}
		}
	}

	packageMetadata := pkgBundle.Package.PackageMeta[0]
	resolvedOutputFile := resolveOutputFile(originalOutputFile, map[string]string{
		"manifestDir":     manifestDir,
		"spkgDefaultName": fmt.Sprintf("%s-%s.spkg", manifest.PackageNameFileSlug(packageMetadata.Name), packageMetadata.Version),
		"version":         packageMetadata.Version,
	})

	zlog.Debug("resolved output file", zap.String("original", originalOutputFile), zap.String("resolved", resolvedOutputFile))

	outputDir := filepath.Dir(resolvedOutputFile)
	if err := os.MkdirAll(outputDir, os.ModePerm); err != nil {
		return fmt.Errorf("create output directories: %w", err)
	}

	cnt, err := marshalPackage(pkgBundle.Package)
	if err != nil {
		return fmt.Errorf("marshalling package: %w", err)
	}

	if err := os.WriteFile(resolvedOutputFile, cnt, 0644); err != nil {
		fmt.Println("")
		return fmt.Errorf("writing file: %w", err)
	}

	if !calledFromBuild {
		printPackageDetails(pkgBundle.Package)
	}

	icon := "✅"
	if calledFromBuild {
		icon = "📦"
	}

	finalOutputFile := resolvedOutputFile
	if displayDir != "" {
		if rel, err := filepath.Rel(displayDir, resolvedOutputFile); err == nil {
			finalOutputFile = rel
		}
	}

	fmt.Printf("%s Package created successfully at %s", icon, finalOutputFile)

	warned := warnIncompletePackage(pkgBundle.Package, warningsConfig{Indent: "  ", DisableImageWarning: true})
	if warned && calledFromBuild {
		fmt.Println()
	}

	return nil
}

func resolveOutputFile(input string, bindings map[string]string) string {
	for k, v := range bindings {
		input = strings.ReplaceAll(input, `{`+k+`}`, v)
	}

	return input
}

// marshalPackage encodes a package with map entries in key order, so packing the same inputs twice gives the
// same bytes. Plain proto.Marshal writes map entries in Go's random iteration order, which changes the .spkg
// digest of a package with a multi-entry map, such as `networks`, from one pack to the next.
func marshalPackage(pkg *pbsubstreams.Package) ([]byte, error) {
	return proto.MarshalOptions{Deterministic: true}.Marshal(pkg)
}
