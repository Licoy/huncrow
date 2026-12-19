package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/egoist/mygo"
	mygonetproxy "github.com/egoist/mygo/netproxy"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/plugins/updater/native"

	"github.com/Licoy/huncrow/internal/app"
	"github.com/Licoy/huncrow/internal/appupdate"
	"github.com/Licoy/huncrow/internal/cli"
	"github.com/Licoy/huncrow/internal/fileassoc"
	"github.com/Licoy/huncrow/internal/fonts"
	"github.com/Licoy/huncrow/internal/idemcp"
	"github.com/Licoy/huncrow/internal/langpack"
	"github.com/Licoy/huncrow/internal/llm"
	"github.com/Licoy/huncrow/internal/macservices"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/userpath"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

//go:embed mygo.json
var appConfig []byte

func main() {
	args := os.Args[1:]
	if code, ok := userpath.RunInstaller(args); ok {
		os.Exit(code)
	}
	if code, ok := fileassoc.RunInstaller(args, appConfig); ok {
		os.Exit(code)
	}
	if code, ok := remotessh.RunAskPass(args, os.Getenv, os.Stdout); ok {
		os.Exit(code)
	}
	if code, ok := idemcp.RunStdioBridge(args, os.Getenv, os.Stdin, os.Stdout); ok {
		os.Exit(code)
	}
	if err := fonts.Register(); err != nil {
		log.Fatal(err)
	}
	// The parser reports a missing cwd when it needs to resolve a relative path.
	wd, _ := os.Getwd()
	req, err := cli.Parse(args, wd)
	if err != nil {
		os.Exit(cliExit(err))
	}
	detach := cli.ShouldDetach(os.Getenv, mygo.IsDev())
	if err := os.Unsetenv("HUNCROW_CLI_DETACHED"); err != nil {
		log.Print(err)
	}
	if detach {
		exe, err := os.Executable()
		if err == nil {
			err = cli.Detach(exe, args)
		}
		if err == nil {
			return
		}
		log.Printf("huncrow: detach: %v", err)
	}
	dataDir, err := cli.UserDataOverride(runtime.GOOS, os.Getenv("HUNCROW_USER_DATA"), os.Executable)
	if err != nil {
		showUserDataError(err)
		os.Exit(1)
	}
	if dataDir != "" {
		mygo.App.SetPath(mygo.PathUserData, dataDir)
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	version, err := appVersion()
	if err != nil {
		log.Fatal(err)
	}
	a := app.NewApp(launchOptions(version))
	if err := registerOpenRequests(a, req, wd); err != nil {
		log.Fatal(err)
	}
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// Packaged Windows apps have no console. Run only the native error dialog
// so an invalid portable directory is visible without opening the editor.
func showUserDataError(cause error) {
	log.Print(cause)
	mygo.App.WhenReady(func() {
		if _, err := mygo.Dialog.Message(mygo.MessageOptions{
			Type:    mygo.MessageError,
			Title:   mygo.App.Name(),
			Message: locales.ThemeNoUserData(),
			Detail:  cause.Error(),
		}); err != nil {
			log.Print(err)
		}
		mygo.App.Quit()
	})
	if err := mygo.App.Run(); err != nil {
		log.Print(err)
	}
}

func registerOpenRequests(a *app.App, req cli.Request, wd string) error {
	var extensions []string
	if mygo.App.IsPackaged() {
		config, err := fileassoc.Parse(appConfig)
		if err != nil {
			return err
		}
		extensions = config.Extensions()
	}
	initialFiles := req.ArgumentOpenFiles(os.Args[1:], wd, extensions)
	var launchFiles, forwardedFiles *cli.ArgumentOpenFiles
	mygo.App.OnSecondInstance(func(args []string, wd string) {
		forwardedFiles = nil
		req, err := cli.Parse(args, wd)
		if err != nil {
			log.Printf("huncrow: second instance: %v", err)
			return
		}
		a.Open(req)
		// MyGo delivers the argument files before running another queued task.
		if pending := req.ArgumentOpenFiles(args, wd, extensions); pending != nil {
			forwardedFiles = pending
			mygo.App.WhenReady(pending.Clear)
		}
	})
	// MyGo also delivers files opened from Finder or the Dock via OnOpenFile.
	ready := false
	mygo.App.OnOpenFile(func(path string) {
		if forwardedFiles.Consume(path) || launchFiles.Consume(path) {
			return
		}
		r, err := cli.Parse([]string{"--", path}, wd)
		if err != nil {
			log.Printf("huncrow: open %s: %v", path, err)
			return
		}
		if !ready {
			req.Folders = append(req.Folders, r.Folders...)
			req.Files = append(req.Files, r.Files...)
			req.Missing = append(req.Missing, r.Missing...)
			return
		}
		a.Open(r)
	})
	mygo.App.WhenReady(func() {
		ready = true
		registerServices(a, wd)
		a.Start(req)
		if initialFiles != nil {
			// MyGo queues launchArgs after this hook. Arm before that task and
			// queue cleanup behind it so later Finder opens stay independent.
			mygo.App.WhenReady(func() {
				launchFiles = initialFiles
				mygo.App.WhenReady(initialFiles.Clear)
			})
		}
	})
	return nil
}

// registerServices serves the items of the macOS Services menu declared in
// mygo.json, which open the files and folders selected in Finder.
func registerServices(a *app.App, wd string) {
	err := macservices.Register(func(sr macservices.Request) {
		r, err := cli.Parse(append([]string{"--"}, sr.Paths...), wd)
		if err != nil {
			log.Printf("huncrow: service: %v", err)
			return
		}
		r.NewWindow = sr.NewWindow
		// Reply to the app that called the service before opening windows.
		go mygo.RunOnMain(func() { a.Open(r) })
	})
	if err != nil {
		log.Printf("huncrow: services: %v", err)
	}
}

func cliExit(err error) int {
	var usage *cli.UsageError
	switch {
	case errors.Is(err, cli.ErrHelp):
		fmt.Print(cli.Usage("huncrow"))
		return 0
	case errors.Is(err, cli.ErrVersion):
		version, err := appVersion()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(version)
		return 0
	case errors.As(err, &usage):
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprint(os.Stderr, cli.Usage("huncrow"))
		return 2
	default:
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
}

func appVersion() (string, error) {
	if version := mygo.App.Version(); version != "" {
		return version, nil
	}
	var config struct{ Version string }
	if err := json.Unmarshal(appConfig, &config); err != nil {
		return "", err
	}
	mygo.App.SetVersion(config.Version)
	return mygo.App.Version(), nil
}

func launchOptions(version string) app.Options {
	dataDir := userData()
	var langPackDir string
	if dataDir != "" {
		langPackDir = filepath.Join(dataDir, "locales")
	}
	packs, langPackErr := loadLanguagePacks(langPackDir)
	if langPackErr != nil {
		log.Printf("language packs: %v", langPackErr)
	}
	open, openSet := os.LookupEnv("HUNCROW_OPEN")
	_, skipOnboarding := os.LookupEnv("HUNCROW_SKIP_ONBOARDING")
	devTools := mygo.DevToolsDisabled
	if os.Getenv("HUNCROW_DEVTOOLS") != "" {
		devTools = mygo.DevToolsEnabled
	}
	loginEnv := &shellenv.Cache{}
	proxy, proxyErr := configureProxyWithLoginEnv(dataDir, loginEnv)
	if proxyErr != nil {
		log.Printf("load proxy settings: %v", proxyErr)
	}
	return app.Options{
		UserData: dataDir,
		StateDir: stateDir(dataDir),
		HomeDir:  homeDir(),
		Environ:  os.Environ,
		LoginEnv: func(ctx context.Context) ([]string, error) {
			return loginEnv.Resolve(ctx, 5*time.Second)
		},
		Trasher:           trasher{},
		Watcher:           watchFiles,
		Proxy:             proxy,
		AISecrets:         aiSecrets{mygo.Secrets},
		SSHSecrets:        sshSecrets{mygo.Secrets},
		AppVersion:        version,
		AppConfig:         appConfig,
		Executable:        os.Executable,
		RemoteDevProvider: configureRemoteDevProvider(dataDir, version),
		Updates:           configureUpdates(dataDir, proxy, proxyErr),
		FileAssoc:         fileAssocDefaulter(),
		LangPacks:         packs,
		LangPackDir:       langPackDir,
		LangPackErr:       langPackErr,
		Open:              open,
		SkipOnboarding:    openSet || skipOnboarding,
		DevTools:          devTools,
	}
}

func configureRemoteDevProvider(dataDir, version string) remotessh.DevBinaryProvider {
	if dataDir == "" {
		return nil
	}
	if mygo.App.IsPackaged() && !mygo.IsDev() && os.Getenv("HUNCROW_REMOTE_REPO") == "" {
		return nil
	}
	repoDir := findRemoteSourceRepo()
	if repoDir == "" {
		return nil
	}
	var ldflags string
	if version != "" {
		ldflags = "-s -w -X main.Version=" + version
	}
	return &remotessh.GoBuildProvider{
		RepoDir:  repoDir,
		CacheDir: filepath.Join(dataDir, "remote-cache"),
		LDFlags:  ldflags,
	}
}

func findRemoteSourceRepo() string {
	if envRepo := os.Getenv("HUNCROW_REMOTE_REPO"); envRepo != "" {
		if hasRemoteServerSource(envRepo) {
			return envRepo
		}
		return ""
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		if repo := walkUpForRemoteSource(wd); repo != "" {
			return repo
		}
	}
	if _, file, _, ok := runtime.Caller(0); ok && file != "" {
		if repo := walkUpForRemoteSource(filepath.Dir(file)); repo != "" {
			return repo
		}
	}
	return ""
}

func walkUpForRemoteSource(dir string) string {
	cur := filepath.Clean(dir)
	for range 8 {
		if hasRemoteServerSource(cur) {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

func hasRemoteServerSource(dir string) bool {
	if info, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil || info.IsDir() {
		return false
	}
	if info, err := os.Stat(filepath.Join(dir, "cmd", "huncrow-remote", "main.go")); err != nil || info.IsDir() {
		return false
	}
	return true
}

func configureProxy(dataDir string) (*netproxy.Service, error) {
	return configureProxyWithLoginEnv(dataDir, nil)
}

func configureProxyWithLoginEnv(dataDir string, loginEnv *shellenv.Cache) (*netproxy.Service, error) {
	if dataDir == "" {
		return nil, errors.New("user data directory is unavailable")
	}
	if loginEnv == nil {
		loginEnv = &shellenv.Cache{}
	}
	// Keep an invalid-on-disk service so the editor can repair its settings.
	return netproxy.New(netproxy.Options{
		Path:        app.SettingsPath(dataDir),
		Secrets:     proxySecrets{mygo.Secrets},
		SystemProxy: mygonetproxy.Proxy,
		Environment: func(ctx context.Context) ([]string, error) {
			return loginEnv.Resolve(ctx, 5*time.Second)
		},
	})
}

type proxySecrets struct{ mygo.SecretsModule }

func (s proxySecrets) Get(key string) ([]byte, error) {
	value, err := s.SecretsModule.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, netproxy.ErrSecretNotFound
	}
	return value, err
}

type aiSecrets struct{ mygo.SecretsModule }

func (s aiSecrets) Get(key string) ([]byte, error) {
	value, err := s.SecretsModule.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, llm.ErrSecretNotFound
	}
	return value, err
}

type sshSecrets struct{ mygo.SecretsModule }

func (s sshSecrets) Get(key string) ([]byte, error) {
	value, err := s.SecretsModule.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, remotessh.ErrSecretNotFound
	}
	return value, err
}

// fileAssocDefaulter reads and changes whether the system opens the
// fileAssociations of mygo.json with Huncrow, nil if they can't be read.
func fileAssocDefaulter() app.FileAssoc {
	cfg, err := fileassoc.Parse(appConfig)
	if err != nil {
		log.Printf("file associations: %v", err)
		return nil
	}
	return fileassoc.NewDefaulter(cfg)
}

func loadLanguagePacks(dir string) (langpack.Result, error) {
	result, err := langpack.Load(dir, locales.Files(), "en", locales.Catalog.Languages())
	if err != nil || len(result.Packs) == 0 {
		return result, err
	}
	if err := locales.Catalog.Add(result.FS()); err != nil {
		result.Packs = nil
		return result, err
	}
	return result, nil
}

var (
	_ mygo.UpdateSource = (*appupdate.Source)(nil)
	_ app.Updates       = (*appUpdates)(nil)
)

const startupUpdateCheckDelay = 4 * time.Second

func isExternallyManagedInstall(goos string, executable func() (string, error)) bool {
	if goos != "windows" || executable == nil {
		return false
	}
	exe, err := executable()
	if err != nil {
		return false
	}
	return appupdate.IsScoopManagedExecutable(exe)
}

func configureUpdates(dataDir string, proxy *netproxy.Service, proxyErr error) app.Updates {
	if isExternallyManagedInstall(runtime.GOOS, os.Executable) {
		return nil
	}
	s := settings.Defaults()
	if dataDir != "" {
		var err error
		s, _, err = settings.Load(app.SettingsPath(dataDir))
		if err != nil {
			log.Printf("load update settings: %v", err)
		}
	}
	stopSource := configureUpdateSource(proxy, proxyErr, mygo.Updater.SetSource)
	mygo.Use(native.New(updater.Options{
		DisableAutomaticChecks: true,
	}))
	// Use registers the updater synchronously. Turn off any previously saved
	// plugin auto-check flag before App.Run so appupdate.Service owns immediate
	// startup and periodic silent checks without duplicate requests.
	if updater.AutomaticChecks() {
		updater.SetAutomaticChecks(false)
	}
	return newAppUpdates(stateDir(dataDir), s, nativeUpdaterHooks{
		enabled: mygo.Updater.Enabled,
		check: func(ctx context.Context) (string, error) {
			up, err := mygo.Updater.Check(ctx)
			if err != nil || up == nil {
				return "", err
			}
			return up.Version, nil
		},
		manualCheck:    updater.CheckForUpdates,
		prompt:         func(string) { updater.CheckForUpdates() },
		available:      updater.AvailableVersion,
		lastCheck:      updater.LastCheck,
		onChange:       updater.OnChange,
		onInstalled:    updater.OnInstalled,
		onPowerResume:  mygo.Power.OnResume,
		dispatch:       func(fn func()) { go mygo.RunOnMain(fn) },
		skippedVersion: func() string { return readPluginSkippedVersion(dataDir, log.Printf) },
		stopSource:     stopSource,
		logf:           log.Printf,
		startupDelay:   startupUpdateCheckDelay,
	})
}

type nativeUpdaterHooks struct {
	enabled        func() bool
	check          func(context.Context) (string, error)
	manualCheck    func()
	prompt         func(string)
	available      func() string
	lastCheck      func() time.Time
	onChange       func(func()) func()
	onInstalled    func(func()) func()
	onPowerResume  func(func()) func()
	dispatch       func(func())
	skippedVersion func() string
	stopSource     func()
	logf           func(string, ...any)
	startupDelay   time.Duration
}

func newAppUpdates(appStateDir string, s settings.Settings, h nativeUpdaterHooks) *appUpdates {
	var checkStatePath string
	if appStateDir != "" {
		checkStatePath = filepath.Join(appStateDir, "update-check.json")
	}
	var initialLastCheck time.Time
	if h.lastCheck != nil {
		initialLastCheck = h.lastCheck()
	}
	enabled := false
	if h.enabled != nil {
		enabled = h.enabled()
	}
	skipped := h.skippedVersion
	svc := appupdate.NewService(appupdate.ServiceOptions{
		Enabled:          enabled,
		AutomaticChecks:  s.UpdateAutoCheck,
		Interval:         s.UpdateInterval(),
		StartupDelay:     h.startupDelay,
		StatePath:        checkStatePath,
		InitialLastCheck: initialLastCheck,
		Check:            h.check,
		ManualCheck:      h.manualCheck,
		Prompt:           h.prompt,
		SkippedVersion:   skipped,
		Dispatch:         h.dispatch,
		Logf:             h.logf,
	})

	var offChange, offInstalled, offResume func()
	if h.onChange != nil {
		offChange = h.onChange(func() {
			var avail string
			if h.available != nil {
				avail = h.available()
			}
			var last time.Time
			if h.lastCheck != nil {
				last = h.lastCheck()
			}
			var skippedVer string
			if skipped != nil {
				skippedVer = skipped()
			}
			svc.SyncExternal(avail, last, skippedVer)
		})
	}
	if h.onInstalled != nil {
		offInstalled = h.onInstalled(func() {
			var avail string
			if h.available != nil {
				avail = h.available()
			}
			svc.MarkInstalled(avail)
		})
	}
	if h.onPowerResume != nil {
		offResume = h.onPowerResume(svc.Resume)
	}
	return &appUpdates{
		svc: svc,
		beforeStop: func() {
			if offResume != nil {
				offResume()
			}
			if offChange != nil {
				offChange()
			}
			if offInstalled != nil {
				offInstalled()
			}
		},
		afterStop: h.stopSource,
	}
}

func readPluginSkippedVersion(dataDir string, logf func(string, ...any)) string {
	if dataDir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(dataDir, "updater.json"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) && logf != nil {
			logf("read updater state: %v", err)
		}
		return ""
	}
	var st struct {
		SkippedVersion string `json:"skippedVersion"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		if logf != nil {
			logf("parse updater state: %v", err)
		}
		return ""
	}
	return st.SkippedVersion
}

func configureUpdateSource(proxy *netproxy.Service, proxyErr error, setSource func(mygo.UpdateSource)) func() {
	if proxy == nil {
		setSource(failedUpdateSource{err: proxyErr})
		return nil
	}
	target := runtime.GOOS + "-" + runtime.GOARCH
	return proxy.OnChange(func(snapshot netproxy.Snapshot) {
		source, err := appupdate.NewSource(appConfig, target, snapshot)
		if err != nil {
			log.Printf("configure update source: %v", err)
			setSource(failedUpdateSource{err: err})
			return
		}
		setSource(localizedUpdateSource{source})
	})
}

type failedUpdateSource struct{ err error }

func (s failedUpdateSource) Manifest(context.Context, bool) (io.ReadCloser, error) {
	return nil, updateMessage{locales.UpdateSourceUnavailable(), s.err}
}

func (s failedUpdateSource) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, updateMessage{locales.UpdateSourceUnavailable(), s.err}
}

type localizedUpdateSource struct{ *appupdate.Source }

func (s localizedUpdateSource) Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error) {
	return localizedUpdateResponse(s.Source.Manifest(ctx, prereleases))
}

func (s localizedUpdateSource) Open(ctx context.Context, url string) (io.ReadCloser, error) {
	return localizedUpdateResponse(s.Source.Open(ctx, url))
}

func localizedUpdateResponse(body io.ReadCloser, err error) (io.ReadCloser, error) {
	if err != nil {
		return nil, localizeUpdateError(err)
	}
	return localizedUpdateBody{body}, nil
}

type localizedUpdateBody struct{ io.ReadCloser }

func (b localizedUpdateBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	return n, localizeUpdateError(err)
}

func (b localizedUpdateBody) Close() error { return localizeUpdateError(b.ReadCloser.Close()) }

type updateMessage struct {
	message string
	cause   error
}

func (e updateMessage) Error() string { return e.message }
func (e updateMessage) Unwrap() error { return e.cause }

func localizeUpdateError(err error) error {
	if err == nil || err == io.EOF || errors.Is(err, context.Canceled) {
		return err
	}
	return updateMessage{updateErrorText(err), err}
}

func updateErrorText(err error) string {
	if status, ok := errors.AsType[appupdate.HTTPStatusError](err); ok {
		return locales.UpdateHTTPStatus(int(status))
	}
	if failure, ok := errors.AsType[*netproxy.Error](err); ok {
		switch failure.Kind {
		case netproxy.KindCredentialMissing:
			return locales.UpdateProxyCredentialMissing()
		case netproxy.KindCredentialUnavailable:
			return locales.UpdateProxyCredentialUnavailable()
		case netproxy.KindAuth:
			return locales.UpdateProxyAuthenticationFailed()
		case netproxy.KindConfig:
			return locales.UpdateProxyConfigurationFailed()
		}
		if failure.StatusCode != 0 {
			return locales.UpdateHTTPStatus(failure.StatusCode)
		}
	}
	switch {
	case errors.Is(err, appupdate.ErrHTTPS):
		return locales.UpdateHTTPSRequired()
	case errors.Is(err, appupdate.ErrRedirects):
		return locales.UpdateTooManyRedirects()
	case errors.Is(err, appupdate.ErrPrereleases):
		return locales.UpdatePrereleasesUnsupported()
	case errors.Is(err, appupdate.ErrTLS):
		return locales.UpdateTLSFailed()
	case errors.Is(err, appupdate.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return locales.UpdateRequestTimedOut()
	case errors.Is(err, appupdate.ErrStalled):
		return locales.UpdateDownloadStalled()
	default:
		return locales.UpdateNetworkFailed()
	}
}

type appUpdates struct {
	svc        *appupdate.Service
	beforeStop func()
	afterStop  func()
	closeOnce  sync.Once
}

func (u *appUpdates) Enabled() bool              { return u.svc.Enabled() }
func (u *appUpdates) Start()                     { u.svc.Start() }
func (u *appUpdates) Check()                     { u.svc.Check() }
func (u *appUpdates) Available() string          { return u.svc.Available() }
func (u *appUpdates) LastCheck() time.Time       { return u.svc.LastCheck() }
func (u *appUpdates) SetAutomaticChecks(on bool) { u.svc.SetAutomaticChecks(on) }
func (u *appUpdates) OnChange(fn func()) func()  { return u.svc.OnChange(fn) }

func (u *appUpdates) Close() {
	u.closeOnce.Do(func() {
		if u.beforeStop != nil {
			u.beforeStop()
		}
		u.svc.Close()
		if u.afterStop != nil {
			u.afterStop()
		}
	})
}

// userData is the application data directory, with any launch override
// applied to both the workbench and its plugins.
func userData() string {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		log.Print(err)
		return ""
	}
	return dir
}

// stateDir is the directory of workspace state and recent folders.
func stateDir(userData string) string {
	if userData == "" {
		return ""
	}
	return filepath.Join(userData, "state")
}

// homeDir returns the user's home directory for terminal working directories
// and tilde path formatting.
func homeDir() string {
	dir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return dir
}

// trasher moves the workspace's entries to the system's trash.
type trasher struct{}

func (trasher) Trash(path string) error { return mygo.Shell.TrashItem(path) }

// watchFiles adapts MyGo's file watcher to a workspace subscription.
func watchFiles(ctx context.Context, dir string, o workspace.WatchOptions) (workspace.Watcher, error) {
	opts := mygo.FileWatchOptions{
		Recursive: o.Recursive,
		Ignore:    o.Ignore,
		HintsOnly: o.HintsOnly,
	}
	if runtime.GOOS == "windows" {
		// Windows watches the whole tree with one handle, like macOS.
		opts.MaxEntries = 65536
	}
	fw, err := mygo.WatchFiles(ctx, dir, opts)
	if err != nil {
		return nil, watchError(err)
	}
	return fileWatcher{fw}, nil
}

type fileWatcher struct{ fw *mygo.FileWatcher }

func (w fileWatcher) Next(ctx context.Context) ([]workspace.WatchEvent, error) {
	events, err := w.fw.Next(ctx)
	if err != nil {
		return nil, watchError(err)
	}
	out := make([]workspace.WatchEvent, 0, len(events))
	for _, ev := range events {
		op, ok := watchOps[ev.Op]
		if !ok {
			continue
		}
		out = append(out, workspace.WatchEvent{Op: op, Path: ev.Path, OldPath: ev.OldPath, IsDir: ev.IsDir})
	}
	return out, nil
}

func (w fileWatcher) Close() error { return w.fw.Close() }

func (w fileWatcher) Done() <-chan struct{} { return w.fw.Done() }

// watchOps are the workspace's operations of MyGo's file events.
var watchOps = map[mygo.FileOp]workspace.ChangeOp{
	mygo.FileCreate: workspace.Created,
	mygo.FileWrite:  workspace.Modified,
	mygo.FileRemove: workspace.Removed,
	mygo.FileRename: workspace.Renamed,
	mygo.FileHint:   workspace.Hint,
}

// watchError lets the workspace recognize MyGo's watch limit error.
func watchError(err error) error {
	if errors.Is(err, mygo.ErrWatchLimit) {
		return errors.Join(workspace.ErrWatchLimit, err)
	}
	return err
}
