package buildkit

import (
	"bytes"
	"maps"
	"slices"
	"testing"

	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/solver/pb"
	specs "github.com/opencontainers/image-spec/specs-go/v1"
)

func TestFetchGitSource(t *testing.T) {
	config := Config{
		Repo: "https://github.com/user/repo.git",
		Ref:  "abc123",
	}

	state := fetchGitSource(config)

	// Verify state can be marshaled (basic sanity check)
	_, err := state.Marshal(t.Context(), llb.Platform(specs.Platform{OS: "linux", Architecture: "amd64"}))
	if err != nil {
		t.Fatalf("failed to marshal git source state: %v", err)
	}
}

func TestFetchGitSourceWithContext(t *testing.T) {
	config := Config{
		Repo:    "https://github.com/user/repo.git",
		Ref:     "abc123",
		Context: "apps/web",
	}

	state := fetchGitSource(config)

	_, err := state.Marshal(t.Context(), llb.Platform(specs.Platform{OS: "linux", Architecture: "amd64"}))
	if err != nil {
		t.Fatalf("failed to marshal git source state with context: %v", err)
	}
}

func TestFetchGitSourceWithAuth(t *testing.T) {
	config := Config{
		Repo:       "https://github.com/user/private-repo.git",
		Ref:        "main",
		AuthSecret: "GIT_AUTH_TOKEN",
	}

	state := fetchGitSource(config)

	_, err := state.Marshal(t.Context(), llb.Platform(specs.Platform{OS: "linux", Architecture: "amd64"}))
	if err != nil {
		t.Fatalf("failed to marshal git source state with auth: %v", err)
	}
}

func TestBuildPlanArgs(t *testing.T) {
	tests := []struct {
		name   string
		config Config
		want   []string
	}{
		{
			name:   "basic",
			config: Config{},
			want:   []string{"sugapack", "plan", "/src", "--out", "/out/plan.json"},
		},
		{
			name: "with build cmd",
			config: Config{
				Railpack: RailpackConfig{BuildCmd: "npm run build"},
			},
			want: []string{"sugapack", "plan", "/src", "--out", "/out/plan.json", "--build-cmd", "npm run build"},
		},
		{
			name: "with start cmd",
			config: Config{
				Railpack: RailpackConfig{StartCmd: "npm start"},
			},
			want: []string{"sugapack", "plan", "/src", "--out", "/out/plan.json", "--start-cmd", "npm start"},
		},
		{
			name: "with both",
			config: Config{
				Railpack: RailpackConfig{BuildCmd: "make", StartCmd: "./server"},
			},
			want: []string{"sugapack", "plan", "/src", "--out", "/out/plan.json", "--build-cmd", "make", "--start-cmd", "./server"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildPlanArgs(tt.config)
			if len(got) != len(tt.want) {
				t.Fatalf("buildPlanArgs() = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("buildPlanArgs()[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

// BuildKit prints the plan step's command when planning fails, so variables must
// reach the step only as secret references.
func TestPlanStepDoesNotContainEnvValues(t *testing.T) {
	config := Config{
		Railpack: RailpackConfig{Envs: map[string]string{"NODE_ENV": "marker-1", "API_TOKEN": "marker-2", "NAME_ONLY": ""}},
	}

	args := buildPlanArgs(config)
	wantArgs := []string{"sugapack", "plan", "/src", "--out", "/out/plan.json", "--envs-dir", "/run/secrets/railpack-envs"}
	if !slices.Equal(args, wantArgs) {
		t.Errorf("buildPlanArgs() = %v, want %v", args, wantArgs)
	}

	secrets := map[string]string{}
	for _, dt := range marshalPlanStep(t, config) {
		if bytes.Contains(dt, []byte("marker-")) {
			t.Errorf("plan step definition contains a variable's value: %q", dt)
		}
		var op pb.Op
		if err := op.Unmarshal(dt); err != nil {
			t.Fatal(err)
		}
		for _, m := range op.GetExec().GetMounts() {
			if m.MountType != pb.MountType_SECRET {
				continue
			}
			if m.SecretOpt.Optional {
				t.Errorf("secret %s is optional, so a missing one would go unnoticed", m.SecretOpt.ID)
			}
			secrets[m.SecretOpt.ID] = m.Dest
		}
	}
	wantSecrets := map[string]string{
		"API_TOKEN": "/run/secrets/railpack-envs/API_TOKEN",
		"NODE_ENV":  "/run/secrets/railpack-envs/NODE_ENV",
		// An empty config value means "use the secret", so it needs one too.
		"NAME_ONLY": "/run/secrets/railpack-envs/NAME_ONLY",
	}
	if !maps.Equal(secrets, wantSecrets) {
		t.Errorf("secret mounts = %v, want %v", secrets, wantSecrets)
	}
}

// Secret values are not part of the cache key, so identical definitions would
// share a plan even when the values differ.
func TestPlanStepIsUniqueOnlyWithEnvs(t *testing.T) {
	withEnvs := Config{Railpack: RailpackConfig{Envs: map[string]string{"A": ""}}}
	if slices.EqualFunc(marshalPlanStep(t, withEnvs), marshalPlanStep(t, withEnvs), bytes.Equal) {
		t.Error("two builds with envs have the same plan step, want distinct steps")
	}
	if !slices.EqualFunc(marshalPlanStep(t, Config{}), marshalPlanStep(t, Config{}), bytes.Equal) {
		t.Error("two builds without envs have distinct plan steps, want a cacheable step")
	}
}

func marshalPlanStep(t *testing.T, config Config) [][]byte {
	t.Helper()
	def, err := llb.Scratch().Run(planRunOptions(llb.Scratch(), config)...).Root().Marshal(t.Context(), llb.LinuxAmd64)
	if err != nil {
		t.Fatal(err)
	}
	return def.Def
}

func TestEnvNamePattern(t *testing.T) {
	for _, name := range []string{"API_TOKEN", "my-var", "1"} {
		if !envNamePattern.MatchString(name) {
			t.Errorf("%q is rejected, want accepted", name)
		}
	}
	for _, name := range []string{"", "..", "../TOKEN", "GROUP/TOKEN", "A=B", "A\n"} {
		if envNamePattern.MatchString(name) {
			t.Errorf("%q is accepted, want rejected", name)
		}
	}
}

func TestPlanSourceDir(t *testing.T) {
	tests := []struct {
		config Config
		want   string
	}{
		{config: Config{Repo: "https://github.com/user/widget.git"}, want: "/src/widget"},
		{config: Config{Repo: "https://github.com/user/widget"}, want: "/src/widget"},
		{config: Config{Repo: "https://github.com/user/widget.git", Context: "apps/web/"}, want: "/src/web"},
		{config: Config{Repo: "https://github.com/user/widget.git", Context: "."}, want: "/src/widget"},
	}

	for _, tt := range tests {
		if got := planSourceDir(tt.config); got != tt.want {
			t.Errorf("planSourceDir(%+v) = %q, want %q", tt.config, got, tt.want)
		}
	}
}

func TestParsePlatform(t *testing.T) {
	tests := []struct {
		name string
		opts map[string]string
		want specs.Platform
	}{
		{
			name: "default",
			opts: map[string]string{},
			want: specs.Platform{OS: "linux", Architecture: "amd64"},
		},
		{
			name: "arm64",
			opts: map[string]string{"platform": "linux/arm64"},
			want: specs.Platform{OS: "linux", Architecture: "arm64"},
		},
		{
			name: "arm64 v8",
			opts: map[string]string{"platform": "linux/arm64/v8"},
			want: specs.Platform{OS: "linux", Architecture: "arm64", Variant: "v8"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parsePlatform(tt.opts)
			if got.OS != tt.want.OS || got.Architecture != tt.want.Architecture || got.Variant != tt.want.Variant {
				t.Errorf("parsePlatform() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
