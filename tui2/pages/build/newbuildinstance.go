package build

import (
	"fmt"
	"os"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/streamingfast/substreams/tui2/buildoutput"
)

type SetupNewBuildMsg struct{}

func SetupNewBuildCmd() tea.Cmd {
	return func() tea.Msg {
		return SetupNewBuildMsg{}
	}
}

type NewBuildInstance *BuildInstance

type BuildInstance struct {
	Cmd      *exec.Cmd
	BuildOut *buildoutput.BuildOutput
}

func NewBuild(manifestPath string) (*BuildInstance, error) {
	// Re-run the current binary rather than whatever `substreams` is first on PATH, which may be another version.
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolving current executable: %w", err)
	}

	cmd := exec.Command(executable, "build", manifestPath)
	buildOut := buildoutput.New(cmd)

	return &BuildInstance{
		Cmd:      cmd,
		BuildOut: buildOut,
	}, nil
}
