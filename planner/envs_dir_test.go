package planner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/railwayapp/railpack/core/plan"
	"github.com/stretchr/testify/require"
)

func TestRunReadsEnvsDir(t *testing.T) {
	source := writeFixture(t, map[string]string{
		"package.json": `{"scripts": {"start": "node index.js"}}`,
		"index.js":     ``,
	})
	envs := writeFixture(t, map[string]string{
		"RAILPACK_START_CMD": "node other.js",
		"API_TOKEN":          "marker=line one\nline two\n",
		"EMPTY":              "",
	})
	out := filepath.Join(t.TempDir(), "plan.json")

	require.NoError(t, Run(Options{SourceDir: source, OutputFile: out, EnvsDir: envs}))

	planBytes, err := os.ReadFile(out)
	require.NoError(t, err)
	require.NotContains(t, string(planBytes), "marker")

	var got plan.BuildPlan
	require.NoError(t, json.Unmarshal(planBytes, &got))
	require.Equal(t, "node other.js", got.Deploy.StartCmd)
	require.Equal(t, []string{"API_TOKEN", "RAILPACK_START_CMD"}, got.Secrets)
	require.NotContains(t, got.Deploy.Variables, "API_TOKEN")
}

func TestRunFailsWithoutEnvsDir(t *testing.T) {
	source := writeFixture(t, map[string]string{"index.html": ""})
	out := filepath.Join(t.TempDir(), "plan.json")

	err := Run(Options{SourceDir: source, OutputFile: out, EnvsDir: filepath.Join(source, "missing")})
	require.ErrorIs(t, err, os.ErrNotExist)
}
