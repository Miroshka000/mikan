package cli

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// toolsEnv says that node, the packages of sdk/addon-typescript, and python with httpx2 are there:
// the projects in TypeScript and Python are checked then, and a tool that is missing is a failure.
const toolsEnv = "MIKAN_TEMPLATE_TOOLS"

var (
	allLanguages = []string{"go", "ts", "py"}
	allTemplates = []string{templateHolder, templatePage, templateEvents}
)

func (a *author) initProject(lang, template string, more ...string) string {
	a.t.Helper()
	dir := filepath.Join(a.dir, lang+"-"+template)
	args := append([]string{"init", "--lang", lang, "--template", template, "--dir", dir}, more...)
	a.mustRun(args...)
	return dir
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Each project has a manifest the panel takes, with a reason at every permission, and pack and sign
// find in it what they need.
func TestInit(t *testing.T) {
	a := newAuthor(t)
	for _, lang := range allLanguages {
		for _, template := range allTemplates {
			t.Run(lang+" "+template, func(t *testing.T) {
				dir := a.initProject(lang, template, "acme/hello")
				p, err := openProject(dir)
				if err != nil {
					t.Fatal(err)
				}
				if _, key, err := p.publisher(); err != nil || !key.Equal(rfcKey(t).Public()) {
					t.Errorf("publisher.key is not the author's: %v", err)
				}
				if p.manifest.Runtime.Image != "ghcr.io/acme/hello" || p.checkComplete() == nil {
					t.Errorf("runtime is %+v, want the image of ns without a digest", p.manifest.Runtime)
				}
				for _, permission := range p.manifest.Permissions {
					if permission.Why["ru"] == "" || permission.Why["en"] == "" {
						t.Errorf("%s has no why", permission.Scope)
					}
				}
				if hasPages := p.manifest.Contributes.UI != nil; hasPages != (template == templatePage) {
					t.Errorf("contributes.ui: %v", hasPages)
				} else if hasPages {
					a.mustRun("pack", "--dir", a.localCopy(dir))
				}
				checkFiles(t, dir)
			})
		}
	}
	a.keptSecret(rfcKey(t))
}

// localCopy makes the project at dir a local one, which pack packs without docker and git.
func (a *author) localCopy(dir string) string {
	a.t.Helper()
	local := dir + "-local"
	if err := os.CopyFS(local, os.DirFS(dir)); err != nil {
		a.t.Fatal(err)
	}
	text := strings.Replace(readText(a.t, filepath.Join(dir, manifestFile)), "acme/hello", localNS+"/hello", 1)
	text = regexp.MustCompile(`"publisher": .*\n`).ReplaceAllString(text, "")
	if err := os.WriteFile(filepath.Join(local, manifestFile), []byte(text), 0o600); err != nil {
		a.t.Fatal(err)
	}
	return local
}

// checkFiles holds what every project of a publisher keeps to.
func checkFiles(t *testing.T, dir string) {
	t.Helper()
	pinned := regexp.MustCompile(`^FROM (scratch|.*@sha256:[0-9a-f]{64}.*)$`)
	for line := range strings.Lines(readText(t, filepath.Join(dir, "Dockerfile"))) {
		if strings.HasPrefix(line, "FROM") && !pinned.MatchString(strings.TrimSpace(line)) {
			t.Errorf("the image is not pinned by digest: %s", line)
		}
	}
	workflow := readText(t, filepath.Join(dir, ".github", "workflows", "release.yml"))
	action := regexp.MustCompile(`uses: [\w./-]+@[0-9a-f]{40} # v`)
	if want := strings.Count(workflow, "uses: "); want == 0 || len(action.FindAllString(workflow, -1)) != want {
		t.Error("an action of the workflow is not pinned by commit")
	}
	at := 0
	for _, step := range []string{"environment: publish", "mikan-addon@v1.0.0-rc.1", "mikan-addon pack", "attest-build-provenance@", "mikan-addon sign", "secrets.MIKAN_PUBLISHER_KEY", "mikan-addon publish"} {
		next := strings.Index(workflow[at:], step)
		if next < 0 {
			t.Fatalf("the workflow has no %q after the step before it", step)
		}
		at += next
	}
	if strings.Count(workflow, "secrets.") != 1 {
		t.Error("a step besides sign gets a secret")
	}
	if !strings.Contains(readText(t, filepath.Join(dir, ".gitignore")), "*.pem\n") {
		t.Error(".gitignore lets a private key into the repository")
	}
	if !strings.Contains(readText(t, filepath.Join(dir, ".dockerignore")), "**/*.pem\n") {
		t.Error(".dockerignore lets a private key of a folder into the build")
	}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if text := readText(t, path); strings.ContainsAny(text, "\r") || strings.Contains(text, "[[") || strings.HasSuffix(path, templateSuffix) {
			t.Errorf("%s is not a finished file with LF", path)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

func TestInitLocal(t *testing.T) {
	a := newAuthor(t)
	dir := a.initProject("go", templateEvents, "--local", "hello")
	p, err := openProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p.manifest.Ref != "local/hello" || p.manifest.Publisher != nil {
		t.Errorf("ref %s with the publisher %v", p.manifest.Ref, p.manifest.Publisher)
	}
	if _, err := os.Stat(filepath.Join(dir, ".github")); !os.IsNotExist(err) {
		t.Errorf("a local addon has a workflow that signs: %v", err)
	}
}

func TestInitAnotherRegistry(t *testing.T) {
	a := newAuthor(t)
	dir := a.initProject("py", templateEvents, "--image", "registry.example.com:5000/acme/hello", "acme/hello")
	workflow := readText(t, filepath.Join(dir, ".github", "workflows", "release.yml"))
	if !strings.Contains(workflow, "registry: registry.example.com:5000\n") || strings.Contains(workflow, "packages: write") {
		t.Error("the workflow does not push to the registry of the image alone")
	}
	if got := readText(t, filepath.Join(dir, "requirements.txt")); got != "mikan-addon-sdk==1.0.0rc1\n" {
		t.Errorf("requirements.txt is %q", got)
	}
}

// What gets into the files is checked before, and nothing is written when it is refused.
func TestInitRefuses(t *testing.T) {
	a := newAuthor(t)
	good := []string{"--lang", "go", "--template", "events"}
	for name, c := range map[string]struct {
		code int
		want string
		args []string
	}{
		"a language":            {exitUsage, "--lang is", []string{"--lang", "rust", "--template", "events", "acme/hello"}},
		"a template":            {exitUsage, "--template is", []string{"--lang", "go", "--template", "../go", "acme/hello"}},
		"no namespace":          {exitUsage, "--local", append(good, "hello")},
		"the local namespace":   {exitUsage, "no namespace", append(good, "local/hello")},
		"a name with a quote":   {exitUsage, "/ref", append(good, `acme/he"llo`)},
		"a name with a line":    {exitUsage, "/ref", append(good, "acme/hello\n")},
		"a path for a name":     {exitUsage, "/ref", append(good, "acme/../../x")},
		"an image with a line":  {exitUsage, "/runtime", append(good, "--image", "ghcr.io/acme/x\nrun: id", "acme/hello")},
		"an image with a tag":   {exitUsage, "/runtime", append(good, "--image", "ghcr.io/acme/x:1", "acme/hello")},
		"a local image":         {exitUsage, "--image", append(good, "--local", "--image", "ghcr.io/acme/x", "hello")},
		"a version of a commit": {exitUsage, "--sdk", append(good, "--sdk", "1.0.1-0.20261201100000-9f2c4e1d7a3b", "acme/hello")},
		"no key":                {exitFailed, "key new", append(good, "other/hello")},
	} {
		dir := filepath.Join(a.dir, "refused")
		code, _, stderr := a.run("", append([]string{"init", "--dir", dir}, c.args...)...)
		if code != c.code || !strings.Contains(stderr, c.want) {
			t.Errorf("%s: exit code %d, %q, want %d with %q", name, code, stderr, c.code, c.want)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("%s: a folder was made", name)
		}
	}
}

func TestInitTakesOnlyAnEmptyFolder(t *testing.T) {
	a := newAuthor(t)
	a.refused("not empty", "init", "--lang", "go", "--template", "events", "--dir", a.dir, "acme/hello")
	if a.read(manifestFile) != testManifest {
		t.Error("init has changed a file")
	}
	repository := filepath.Join(a.dir, "cloned")
	if err := os.MkdirAll(filepath.Join(repository, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	a.mustRun("init", "--lang", "go", "--template", "events", "--dir", repository, "acme/hello")
}

// execute runs a tool in a project and wants it to end well.
func execute(t *testing.T, dir string, env []string, name string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

func sdkDir(t *testing.T, parts ...string) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join(append([]string{"..", "..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// The projects in Go are vetted against this module, and so compiled.
func TestInitGoBuilds(t *testing.T) {
	a := newAuthor(t)
	for _, template := range allTemplates {
		dir := a.initProject("go", template, "acme/hello")
		execute(t, dir, nil, "go", "mod", "edit", "-replace=github.com/Miroshka000/mikan/sdk/addon-go="+sdkDir(t, "addon-go"))
		execute(t, dir, []string{"GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off"}, "go", "vet", ".")
	}
}

func needTools(t *testing.T) {
	t.Helper()
	if os.Getenv(toolsEnv) == "" {
		t.Skipf("%s is not set: it takes node with the packages of sdk/addon-typescript, and python with httpx2", toolsEnv)
	}
}

// The projects in TypeScript pass tsc against the SDK built in sdk/addon-typescript.
func TestInitTypeScriptChecks(t *testing.T) {
	needTools(t)
	a := newAuthor(t)
	sdk := sdkDir(t, "addon-typescript")
	packages := filepath.Join(sdk, "node_modules")
	for _, template := range allTemplates {
		dir := a.initProject("ts", template, "acme/hello")
		config := fmt.Sprintf(`{"extends": "./tsconfig.json", "compilerOptions": {"typeRoots": [%q], "paths": {"@getmikan/addon-sdk": [%q]}}}`,
			filepath.ToSlash(filepath.Join(packages, "@types")), filepath.ToSlash(filepath.Join(sdk, "dist", "index.d.ts")))
		if err := os.WriteFile(filepath.Join(dir, "tsconfig.local.json"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		execute(t, dir, nil, "node", filepath.Join(packages, "typescript", "bin", "tsc"), "-p", "tsconfig.local.json")
	}
}

// The projects in Python are imported with the SDK of sdk/addon-python, which reads their handlers.
func TestInitPythonImports(t *testing.T) {
	needTools(t)
	a := newAuthor(t)
	for _, template := range allTemplates {
		dir := a.initProject("py", template, "acme/hello")
		execute(t, dir, []string{"PYTHONPATH=" + sdkDir(t, "addon-python"), "PYTHONDONTWRITEBYTECODE=1"}, "python", "-W", "error", "-c", "import main; assert main.addon")
	}
}
