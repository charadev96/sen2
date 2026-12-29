package launcher

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/charadev96/sen2/internal/config"
	"github.com/charadev96/sen2/internal/log"
)

// Options controls how the static-plugin launcher builds and executes sen2.
type Options struct {
	ConfigPath string
	SavesDir   string
	BuildDir   string
	Addr       string
	LAN        bool
	Test       bool
	BuildOnly  bool
	Stdout     io.Writer
	Stderr     io.Writer
}

type opponentSpec struct {
	raw        string
	pkgPath    string
	version    string
	remote     bool
	replaceMod string
	replaceDir string
}

// Run loads config, resolves and verifies all configured opponent packages,
// builds the sen2 server binary with static opponent imports, and executes it
// (unless opts.BuildOnly is true).
func Run(opts Options) error {
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.ConfigPath == "" {
		opts.ConfigPath = "data/config.yaml"
	}
	if opts.SavesDir == "" {
		opts.SavesDir = "data/saves"
	}
	if opts.Addr == "" {
		opts.Addr = ":8080"
	}

	binPath, err := Build(opts)
	if err != nil {
		return err
	}
	if opts.BuildOnly {
		log.Infof("launcher: built %s", binPath)
		return nil
	}

	absSaves, err := filepath.Abs(opts.SavesDir)
	if err != nil {
		return fmt.Errorf("resolve saves dir: %w", err)
	}
	absConfig, err := filepath.Abs(opts.ConfigPath)
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}

	runArgs := []string{"-addr", opts.Addr, "-saves", absSaves, "-config", absConfig}
	if opts.LAN {
		runArgs = append(runArgs, "-lan")
	}
	cmd := exec.Command(binPath, runArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = opts.Stdout
	cmd.Stderr = opts.Stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start sen2 server: %w", err)
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	doneCh := make(chan error, 1)
	go func() {
		doneCh <- cmd.Wait()
	}()

	select {
	case err := <-doneCh:
		return err
	case sig := <-sigCh:
		_ = cmd.Process.Signal(sig)
		return <-doneCh
	}
}

// Build generates the runner module with blank imports for every opponent in
// opts.ConfigPath, verifies all opponent packages, and builds the server binary.
func Build(opts Options) (string, error) {
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.ConfigPath == "" {
		opts.ConfigPath = "data/config.yaml"
	}

	repoRoot, modPath, goVer, err := findModuleRoot()
	if err != nil {
		return "", err
	}

	cfg, err := config.Load(opts.ConfigPath)
	if err != nil {
		return "", err
	}

	buildDir := opts.BuildDir
	if buildDir == "" {
		buildDir = filepath.Join(repoRoot, "data", ".build")
	}
	buildDir, err = filepath.Abs(buildDir)
	if err != nil {
		return "", fmt.Errorf("resolve build dir: %w", err)
	}

	specs := make([]opponentSpec, 0, len(cfg.Opponents))
	for _, entry := range cfg.Opponents {
		sp, err := resolveSpec(entry, repoRoot, modPath)
		if err != nil {
			return "", err
		}
		specs = append(specs, sp)
	}

	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		return "", fmt.Errorf("create build dir %q: %w", buildDir, err)
	}

	if err := writeGoMod(buildDir, modPath, goVer, repoRoot, specs); err != nil {
		return "", err
	}
	if err := writeRunnerMain(buildDir, modPath, specs); err != nil {
		return "", err
	}

	// Pull any external module opponent packages via the Go module system.
	var remoteTargets []string
	for _, sp := range specs {
		if !sp.remote {
			continue
		}
		target := sp.pkgPath
		if sp.version != "" {
			target += "@" + sp.version
		}
		remoteTargets = append(remoteTargets, target)
	}
	if len(remoteTargets) > 0 {
		log.Infof("launcher: fetching opponent packages %v", remoteTargets)
		args := append([]string{"get"}, remoteTargets...)
		if err := runGo(buildDir, opts.Stdout, opts.Stderr, args...); err != nil {
			return "", fmt.Errorf("fetch opponent packages: %w", err)
		}
	}

	// Tidy dependencies for the generated runner module.
	if err := runGo(buildDir, opts.Stdout, opts.Stderr, "mod", "tidy"); err != nil {
		return "", fmt.Errorf("tidy runner module: %w", err)
	}

	// Verify every configured opponent package resolves to a valid Go package.
	for _, sp := range specs {
		if err := verifyPackage(buildDir, sp.pkgPath); err != nil {
			return "", fmt.Errorf("verify opponent package %q: %w", sp.raw, err)
		}
	}

	if opts.Test && len(specs) > 0 {
		testArgs := make([]string, 0, len(specs)+1)
		testArgs = append(testArgs, "test")
		for _, sp := range specs {
			testArgs = append(testArgs, sp.pkgPath)
		}
		log.Infof("launcher: testing %d opponent package(s)", len(specs))
		if err := runGo(buildDir, opts.Stdout, opts.Stderr, testArgs...); err != nil {
			return "", fmt.Errorf("test opponent packages: %w", err)
		}
	}

	binName := "sen2-server"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(buildDir, binName)

	if len(specs) == 0 {
		log.Warnf("launcher: building server with no opponent packages")
	} else {
		log.Infof("launcher: building server with %d opponent package(s)", len(specs))
	}
	if err := runGo(buildDir, opts.Stdout, opts.Stderr, "build", "-o", binPath, "."); err != nil {
		return "", fmt.Errorf("build sen2 server: %w", err)
	}
	return binPath, nil
}

func resolveSpec(raw, repoRoot, modPath string) (opponentSpec, error) {
	entry := strings.TrimSpace(raw)
	if entry == "" {
		return opponentSpec{}, errors.New("empty opponent package entry")
	}

	pkgPart, version, hasVer := strings.Cut(entry, "@")
	if hasVer && strings.TrimSpace(version) == "" {
		return opponentSpec{}, fmt.Errorf("opponent %q: empty version after @", raw)
	}

	// Local filesystem path (explicitly relative/absolute or existing directory under repoRoot).
	if !hasVer {
		if absDir, ok := existingDir(pkgPart, repoRoot); ok {
			return resolveLocalDir(raw, absDir, repoRoot, modPath)
		}
		if strings.HasPrefix(pkgPart, "./") || strings.HasPrefix(pkgPart, "../") || filepath.IsAbs(pkgPart) {
			return opponentSpec{}, fmt.Errorf("opponent path %q does not exist", raw)
		}
	}

	// Package inside the main sen2 repository module.
	if pkgPart == modPath || strings.HasPrefix(pkgPart, modPath+"/") {
		if hasVer {
			return opponentSpec{}, fmt.Errorf("local opponent %q cannot specify @version", raw)
		}
		rel := strings.TrimPrefix(pkgPart, modPath)
		rel = strings.TrimPrefix(rel, "/")
		dir := filepath.Join(repoRoot, filepath.FromSlash(rel))
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return opponentSpec{}, fmt.Errorf("opponent package %q not found in repository (%s)", raw, dir)
		}
		return opponentSpec{
			raw:     raw,
			pkgPath: pkgPart,
		}, nil
	}

	// External Go module package.
	return opponentSpec{
		raw:     raw,
		pkgPath: pkgPart,
		version: version,
		remote:  true,
	}, nil
}

func resolveLocalDir(raw, absDir, repoRoot, repoModPath string) (opponentSpec, error) {
	// Inside the sen2 repository?
	if rel, err := filepath.Rel(repoRoot, absDir); err == nil && !strings.HasPrefix(rel, "..") {
		pkgPath := repoModPath
		if rel != "." {
			pkgPath += "/" + filepath.ToSlash(rel)
		}
		return opponentSpec{
			raw:     raw,
			pkgPath: pkgPath,
		}, nil
	}

	// External local Go module on disk: walk upward to find its go.mod.
	extRoot, extMod, _, err := findGoModUpward(absDir)
	if err != nil {
		return opponentSpec{}, fmt.Errorf("local opponent %q: %w", raw, err)
	}
	rel, err := filepath.Rel(extRoot, absDir)
	if err != nil {
		return opponentSpec{}, fmt.Errorf("local opponent %q: %w", raw, err)
	}
	pkgPath := extMod
	if rel != "." {
		pkgPath += "/" + filepath.ToSlash(rel)
	}
	return opponentSpec{
		raw:        raw,
		pkgPath:    pkgPath,
		replaceMod: extMod,
		replaceDir: extRoot,
	}, nil
}

func existingDir(p, repoRoot string) (string, bool) {
	candidates := []string{p}
	if !filepath.IsAbs(p) {
		candidates = append(candidates, filepath.Join(repoRoot, p))
	}
	for _, c := range candidates {
		info, err := os.Stat(c)
		if err == nil && info.IsDir() {
			abs, err := filepath.Abs(c)
			if err == nil {
				return abs, true
			}
		}
	}
	return "", false
}

func writeGoMod(buildDir, modPath, goVer, repoRoot string, specs []opponentSpec) error {
	var b strings.Builder
	fmt.Fprintf(&b, "module %s/runner\n\n", modPath)
	fmt.Fprintf(&b, "go %s\n\n", goVer)
	fmt.Fprintf(&b, "require %s v0.0.0\n", modPath)

	seenReplace := map[string]bool{modPath: true}
	var replaces []string
	replaces = append(replaces, fmt.Sprintf("replace %s => %s\n", modPath, filepath.ToSlash(repoRoot)))

	for _, sp := range specs {
		if sp.replaceMod != "" && !seenReplace[sp.replaceMod] {
			seenReplace[sp.replaceMod] = true
			fmt.Fprintf(&b, "require %s v0.0.0\n", sp.replaceMod)
			replaces = append(replaces, fmt.Sprintf("replace %s => %s\n", sp.replaceMod, filepath.ToSlash(sp.replaceDir)))
		}
	}

	b.WriteString("\n")
	for _, r := range replaces {
		b.WriteString(r)
	}

	return os.WriteFile(filepath.Join(buildDir, "go.mod"), []byte(b.String()), 0o644)
}

func writeRunnerMain(buildDir, modPath string, specs []opponentSpec) error {
	var b strings.Builder
	b.WriteString("// Code generated by sen2 launcher. DO NOT EDIT.\n")
	b.WriteString("package main\n\n")
	b.WriteString("import (\n")
	b.WriteString("\t\"flag\"\n\n")
	fmt.Fprintf(&b, "\t%q\n", modPath+"/internal/log")
	fmt.Fprintf(&b, "\t%q\n", modPath+"/internal/web")
	if len(specs) > 0 {
		b.WriteString("\n")
		for _, sp := range specs {
			fmt.Fprintf(&b, "\t_ %q\n", sp.pkgPath)
		}
	}
	b.WriteString(")\n\n")
	b.WriteString("func main() {\n")
	b.WriteString("\taddr := flag.String(\"addr\", \":8080\", \"listen address\")\n")
	b.WriteString("\tsaves := flag.String(\"saves\", \"data/saves\", \"saves directory\")\n")
	b.WriteString("\tcfg := flag.String(\"config\", \"data/config.yaml\", \"config yaml path\")\n")
	b.WriteString("\tlan := flag.Bool(\"lan\", false, \"allow LAN access\")\n")
	b.WriteString("\tflag.Parse()\n")
	b.WriteString("\tif err := web.Run(*addr, *saves, *cfg, *lan); err != nil {\n")
	b.WriteString("\t\tlog.Fatal(err)\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n")

	return os.WriteFile(filepath.Join(buildDir, "main.go"), []byte(b.String()), 0o644)
}

func verifyPackage(buildDir, pkgPath string) error {
	cmd := exec.Command("go", "list", "-f", "{{.ImportPath}}", pkgPath)
	cmd.Dir = buildDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	if strings.TrimSpace(string(out)) == "" {
		return errors.New("package resolved to empty import path")
	}
	return nil
}

func runGo(dir string, stdout, stderr io.Writer, args ...string) error {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func findModuleRoot() (root, modPath, goVer string, err error) {
	if cwd, cerr := os.Getwd(); cerr == nil {
		if r, m, v, ferr := findGoModUpward(cwd); ferr == nil {
			return r, m, v, nil
		}
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		if r, m, v, ferr := findGoModUpward(filepath.Dir(file)); ferr == nil {
			return r, m, v, nil
		}
	}
	return "", "", "", errors.New("could not locate sen2 go.mod")
}

func findGoModUpward(start string) (root, modPath, goVer string, err error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", "", "", err
	}
	for {
		goModPath := filepath.Join(dir, "go.mod")
		if raw, rerr := os.ReadFile(goModPath); rerr == nil {
			m, v, perr := parseGoModHeader(raw)
			if perr != nil {
				return "", "", "", fmt.Errorf("%s: %w", goModPath, perr)
			}
			return dir, m, v, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", "", fmt.Errorf("no go.mod found above %s", start)
		}
		dir = parent
	}
}

func parseGoModHeader(raw []byte) (modPath, goVer string, err error) {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "module ") {
			modPath = strings.TrimSpace(strings.TrimPrefix(line, "module "))
		} else if strings.HasPrefix(line, "go ") {
			goVer = strings.TrimSpace(strings.TrimPrefix(line, "go "))
		}
	}
	if modPath == "" {
		return "", "", errors.New("missing module directive")
	}
	if goVer == "" {
		goVer = "1.25"
	}
	return modPath, goVer, nil
}
