/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"brique_engine/platform/diagnostic"
	"brique_engine/platform/filesystem"
)

//go:embed web_ui_static
var webUIStatic embed.FS

const (
	webUIMaxBody    = 16 << 10
	webUILogTail    = 64 << 10
	webUILogMaxRows = 400
)

// WebUIOptions configures the local administration page of the launcher.
type WebUIOptions struct {
	Store                   Store
	DataDirectory           string
	ControlRuntimeDirectory string
	RuntimeDirectory        string
	// Address is the loopback address to listen on; "127.0.0.1:0" when empty.
	Address string
	// Creation says whether instances can be created from the page (zero value: not available).
	Creation CreationDefaults
	// Publish says whether instances can publish their web UIs from this launcher.
	Publish PublishTools
	Editor  EditorTools
	// OpenBrowser opens an address in a browser; tests replace it, nil means the real one.
	OpenBrowser func(browser, url string) error
	// OpenWorkspace replaces the VS Code launcher in tests.
	OpenWorkspace func(context.Context, string) error
	// DiagnosisTLS replaces the system trust of the diagnosis; tests only.
	DiagnosisTLS *tls.Config
	// Token is the durable access token; a fresh random one is used when empty.
	Token string
}

// WebUI serves the local administration page. It is a client of the launcher control
// protocol and of the registry: it holds no process and no Brique key. Every API call
// needs the ephemeral token (sent as a header, so a foreign page cannot forge it) and
// must come from the exact loopback authority that was bound.
type WebUI struct {
	options  WebUIOptions
	token    string
	listener net.Listener
	server   *http.Server
	hosts    map[string]bool
	// Each engine launcher route holds a single connection.
	engineLocks      sync.Map
	modelCatalogLock sync.Mutex
	deploymentMu     sync.Mutex
	deployments      map[string]deployJob
	creationMu       sync.Mutex
	creationJob      createInstanceJob
	creationDone     chan struct{}
	workspaceMu      sync.Mutex
	workspaces       map[string]workspaceStatus
	workspaceContext context.Context
	cancelWorkspaces context.CancelFunc
	// diagnosing allows one connection diagnosis at a time.
	diagnosing sync.Mutex
	publisher  *publisher
	// bundledRuntime caches the identity of the runtime package this Launcher carries (Creation.runtime).
	bundledRuntime struct {
		once sync.Once
		id   string
	}
}

// webUIPage is the page with its icon addressed by content ("favicon.svg?v=<hash>"): a browser keeps icons in a
// cache of its own, keyed by address and blind to Cache-Control, so a changed icon must get a new address to show.
func webUIPage(static fs.FS) ([]byte, error) {
	page, err := fs.ReadFile(static, "index.html")
	if err != nil {
		return nil, err
	}
	icon, err := fs.ReadFile(static, "favicon.svg")
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(icon)
	const link = `href="favicon.svg"`
	if !strings.Contains(string(page), link) {
		return nil, errors.New("the launcher page does not link favicon.svg")
	}
	return []byte(strings.Replace(string(page), link, `href="favicon.svg?v=`+hex.EncodeToString(sum[:6])+`"`, 1)), nil
}

// StartWebUI binds a loopback listener and starts serving.
func StartWebUI(options WebUIOptions) (*WebUI, error) {
	if options.DataDirectory == "" {
		return nil, errors.New("launcher data directory is required")
	}
	address := options.Address
	if address == "" {
		address = "127.0.0.1:0"
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("the launcher page only listens on a loopback IP address")
	}
	token := options.Token
	if token == "" {
		var err error
		if token, err = newWebUIToken(); err != nil {
			return nil, err
		}
	} else if len(token) < 32 {
		return nil, errors.New("the page token is too short")
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	ui := &WebUI{options: options, token: token, listener: listener, publisher: newPublisher(), workspaces: make(map[string]workspaceStatus)}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	ui.hosts = map[string]bool{net.JoinHostPort(host, port): true}
	if host == "127.0.0.1" {
		ui.hosts[net.JoinHostPort("localhost", port)] = true
	}
	static, err := fs.Sub(webUIStatic, "web_ui_static")
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	page, err := webUIPage(static)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/ready", ui.api(func(_ *http.Request) (any, int, error) {
		return map[string]bool{"ready": true}, 0, nil
	}))
	mux.HandleFunc("GET /api/instances", ui.api(ui.listInstances))
	mux.HandleFunc("POST /api/instances", ui.api(ui.addInstance))
	mux.HandleFunc("GET /api/browser", ui.api(ui.browserSection))
	mux.HandleFunc("POST /api/browser/associate", ui.api(ui.associate))
	mux.HandleFunc("POST /api/browser/dissociate", ui.api(ui.dissociate))
	mux.HandleFunc("POST /api/browser/open", ui.api(ui.openBrowser))
	mux.HandleFunc("POST /api/create-instance", ui.api(ui.createInstance))
	mux.HandleFunc("GET /api/create-instance/{alias}", ui.api(ui.createInstanceStatus))
	mux.HandleFunc("POST /api/instances/{alias}/{action}", ui.api(ui.control))
	mux.HandleFunc("POST /api/instances/{alias}/rename", ui.api(ui.changeAlias))
	mux.HandleFunc("DELETE /api/instances/{alias}", ui.api(ui.changeAlias))
	mux.HandleFunc("POST /api/instances/{alias}/use-runtime", ui.api(ui.useRuntimeHandler))
	mux.HandleFunc("POST /api/instances/{alias}/publish", ui.api(ui.publish))
	mux.HandleFunc("POST /api/instances/{alias}/autostart", ui.api(ui.setAutostart))
	mux.HandleFunc("GET /api/instances/{alias}/logs", ui.api(ui.logs))
	mux.HandleFunc("GET /api/instances/{alias}/mcp", ui.api(ui.mcpStates))
	mux.HandleFunc("POST /api/instances/{alias}/mcp", ui.api(ui.mcpSet))
	mux.HandleFunc("POST /api/instances/{alias}/open-workspace", ui.api(ui.openWorkspace))
	mux.HandleFunc("POST /api/instances/{alias}/security/{action}", ui.api(ui.securityAction))
	mux.HandleFunc("GET /api/instances/{alias}/models", ui.api(ui.models))
	mux.HandleFunc("PUT /api/instances/{alias}/models", ui.api(ui.models))
	mux.HandleFunc("POST /api/instances/{alias}/models/restart", ui.api(ui.restartModelWrapper))
	mux.HandleFunc("POST /api/instances/{alias}/models/probe", ui.api(ui.probeModelConnection))
	mux.HandleFunc("GET /api/models/catalog", ui.api(ui.modelCatalog))
	mux.HandleFunc("POST /api/models/catalog", ui.api(ui.modelCatalog))
	mux.HandleFunc("POST /api/instances/{alias}/deploy-target", ui.api(ui.reviewDeploymentTarget))
	mux.HandleFunc("GET /api/instances/{alias}/deployment", ui.api(ui.deploymentJob))
	mux.HandleFunc("POST /api/instances/{alias}/deployment", ui.api(ui.deploymentJob))
	mux.HandleFunc("POST /api/remotes", ui.api(ui.registerRemote))
	mux.HandleFunc("GET /api/remotes/{remote}/{action}", ui.api(ui.remoteAction))
	mux.HandleFunc("POST /api/remotes/{remote}/{action}", ui.api(ui.remoteAction))
	mux.HandleFunc("POST /api/remotes/{remote}/security/{action}", ui.api(ui.securityAction))
	mux.HandleFunc("GET /api/remotes/{remote}/git", ui.api(ui.remoteGit))
	mux.HandleFunc("GET /api/remotes/{remote}/git/{operation}", ui.api(ui.remoteGit))
	mux.HandleFunc("POST /api/remotes/{remote}/git/{operation}", ui.api(ui.remoteGit))
	mux.HandleFunc("GET /api/remotes/{remote}/models", ui.api(ui.remoteModels))
	mux.HandleFunc("PUT /api/remotes/{remote}/models", ui.api(ui.remoteModels))
	mux.HandleFunc("POST /api/remotes/{remote}/models/{operation}", ui.api(ui.remoteModels))
	ui.deployments = make(map[string]deployJob)
	mux.HandleFunc("POST /api/diagnose", ui.api(ui.diagnose))
	mux.HandleFunc("POST /api/shutdown", ui.api(ui.shutdown))
	ui.server = &http.Server{Handler: ui.guard(mux), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	ui.workspaceContext, ui.cancelWorkspaces = context.WithCancel(context.Background())
	recoverInterruptedCreations(options.Store)
	go func() { _ = ui.server.Serve(listener) }()
	return ui, nil
}

// recoverInterruptedCreations removes what a creation the previous Launcher did not finish left behind (review A1-05,
// X1-06).
func recoverInterruptedCreations(store Store) {
	if store.Directory == "" {
		return
	}
	if recovered, err := store.RecoverInterruptedCreations(); err != nil {
		fmt.Fprintf(os.Stderr, "brique-launcher: %v\n", err)
	} else if len(recovered) > 0 {
		fmt.Fprintf(os.Stderr, "brique-launcher: removed interrupted creations: %s\n", strings.Join(recovered, ", "))
	}
}

func newWebUIToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

const (
	// DefaultWebUIAddress is where `serve` publishes the page, so that it can be bookmarked.
	DefaultWebUIAddress = "127.0.0.1:18300"
	webUITokenFile      = "ui/token"
	webUIAddressFile    = "ui/address"
)

// LoadOrCreateWebUIToken returns the durable page token kept in the private data directory
// (mode 0600). The page keeps it in the browser once opened with the token in the URL, so a
// plain bookmark works afterwards. It is the one place the token lives besides the browser.
func LoadOrCreateWebUIToken(dataDirectory string) (string, error) {
	path := filepath.Join(dataDirectory, webUITokenFile)
	if raw, err := os.ReadFile(path); err == nil {
		if token := strings.TrimSpace(string(raw)); len(token) >= 32 {
			return token, nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	token, err := newWebUIToken()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := filesystem.WriteFileAtomic(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	return token, nil
}

// PublishWebUIAddress records where the page listens, for `brique-launcher ui`.
func PublishWebUIAddress(dataDirectory, address string) error {
	path := filepath.Join(dataDirectory, webUIAddressFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return filesystem.WriteFileAtomic(path, []byte(address+"\n"), 0o600)
}

// RetractWebUIAddress removes the recorded address when the page stops.
func RetractWebUIAddress(dataDirectory string) {
	_ = os.Remove(filepath.Join(dataDirectory, webUIAddressFile))
}

// ReadWebUIAddress returns the recorded page address and the durable token, or an error when
// no supervisor ever published a page.
func ReadWebUIAddress(dataDirectory string) (string, string, error) {
	raw, err := os.ReadFile(filepath.Join(dataDirectory, webUIAddressFile))
	if err != nil {
		return "", "", err
	}
	token, err := LoadOrCreateWebUIToken(dataDirectory)
	return strings.TrimSpace(string(raw)), token, err
}

// Address is the address the page listens on.
func (ui *WebUI) Address() string { return ui.listener.Addr().String() }

// URL is the address to open. The token sits in the fragment: it never reaches a server
// log or a Referer, and the page reads it and sends it back as a header.
func (ui *WebUI) URL() string {
	return "http://" + ui.listener.Addr().String() + "/#token=" + ui.token
}

func (ui *WebUI) Close() error {
	ui.cancelWorkspaces()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := ui.server.Shutdown(ctx); err != nil {
		return err
	}
	ui.creationMu.Lock()
	done := ui.creationDone
	ui.creationMu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// guard refuses a request whose Host is not the bound loopback authority (DNS rebinding)
// or whose Origin, when present, is another site.
func (ui *WebUI) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ui.hosts[r.Host] {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

type webUIHandler func(r *http.Request) (any, int, error)

// api wraps an API handler: token, JSON content type on writes, bounded body, JSON reply.
// webUIHandlerWriteDeadline is above the longest budget of an API handler (the 4-minute security procedure).
const webUIHandlerWriteDeadline = 5 * time.Minute

func (ui *WebUI) api(handler webUIHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		supplied := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(supplied), []byte(ui.token)) != 1 {
			writeWebUIJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "code": webUICodeUnauthorized})
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			if mediaType, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(mediaType) != "application/json" {
				writeWebUIJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "application/json required", "code": webUICodeInvalid})
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, webUIMaxBody)
		}
		// An API handler may work for minutes (a security procedure, a remote start): its answer must still reach the
		// page, so its write deadline is past the longest handler budget instead of the server's 45 s (review F-05).
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(webUIHandlerWriteDeadline))
		value, status, err := handler(r)
		if err != nil {
			if status == 0 {
				status = http.StatusBadGateway
			}
			writeWebUIJSON(w, status, map[string]string{"error": err.Error(), "code": webUIErrorCode(err, status)})
			return
		}
		writeWebUIJSON(w, http.StatusOK, value)
	}
}

// The code of a refused or failed API call (review X3-11): the page decides on it, never on the words of
// "error", which are for people.
const (
	webUICodeInvalid      = "invalid"
	webUICodeUnauthorized = "unauthorized"
	webUICodeNotFound     = "not_found"
	webUICodeConflict     = "conflict"
	webUICodeRefused      = "refused"
	webUICodeInProgress   = "in_progress"
	webUICodeBusy         = "busy"
	webUICodeUnavailable  = "unavailable"
	webUICodeInternal     = "internal"
	webUICodeFailed       = "failed"
)

// webUIError is an API error that says its code itself; any other error gets the code of its HTTP status.
type webUIError struct {
	code string
	err  error
}

func (e *webUIError) Error() string { return e.err.Error() }
func (e *webUIError) Unwrap() error { return e.err }

// inProgress is the refusal of an action because another operation is running: nothing was done, and the
// same action can be asked again when it ends.
func inProgress(message string) error {
	return &webUIError{code: webUICodeInProgress, err: errors.New(message)}
}

// engineControlRefusal is the engine's refusal of a local control operation, with the engine's error_code in the
// message and its meaning in the code of the API answer (review X3-11).
func engineControlRefusal(what, engineCode string) error {
	code := webUICodeFailed
	switch engineCode {
	case "invalid_request":
		code = webUICodeInvalid
	case "stale_generation":
		code = webUICodeConflict
	case "unsupported_operation", "unknown_operation", "security_control_unavailable":
		code = webUICodeUnavailable
	case "security_activation_refused":
		code = webUICodeRefused
	}
	if engineCode == "" {
		engineCode = "no error_code"
	}
	return &webUIError{code: code, err: fmt.Errorf("the engine refused %s (%s)", what, engineCode)}
}

// engineIntentionRefusal is an error answer of the engine to an intention the Launcher sent: the engine's code
// becomes the code of the API answer, and a busy refusal (reason busy, nothing done) is busy.
func engineIntentionRefusal(capability string, problem any) error {
	fields, _ := problem.(map[string]any)
	engineCode, _ := fields["code"].(string)
	message, _ := fields["message"].(string)
	details, _ := fields["details"].(map[string]any)
	reason, _ := details["reason"].(string)
	code := webUICodeFailed
	switch {
	case reason == "busy" || reason == "loop busy":
		code = webUICodeBusy
	case engineCode == "invalid", engineCode == "not_found", engineCode == "conflict", engineCode == "unavailable",
		engineCode == "unauthorized", engineCode == "refused", engineCode == "internal":
		code = engineCode
	}
	text := strings.TrimSpace(message)
	if text == "" {
		text = engineCode
	}
	return &webUIError{code: code, err: fmt.Errorf("%s refused by the engine: %s", capability, text)}
}

func webUIErrorCode(err error, status int) string {
	var coded *webUIError
	if errors.As(err, &coded) {
		return coded.code
	}
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return webUICodeInvalid
	case http.StatusUnauthorized, http.StatusForbidden:
		return webUICodeUnauthorized
	case http.StatusNotFound:
		return webUICodeNotFound
	case http.StatusConflict:
		return webUICodeConflict
	case http.StatusLocked:
		return webUICodeInProgress
	case http.StatusTooManyRequests:
		return webUICodeBusy
	case http.StatusServiceUnavailable:
		return webUICodeUnavailable
	case http.StatusInternalServerError:
		return webUICodeInternal
	}
	return webUICodeFailed
}

func writeWebUIJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func decodeWebUIBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return errors.New("invalid request body")
	}
	return nil
}

// WebUIInstance is the page's view of one registered instance.
type WebUIInstance struct {
	Alias       string `json:"alias"`
	RootPath    string `json:"root_path"`
	RuntimePath string `json:"runtime_path,omitempty"`
	RuntimeID   string `json:"runtime_id,omitempty"`
	// RuntimeUpdate is true when this Launcher carries a runtime package other than the one the instance runs from,
	// or the instance runs from a bare engine: POST /api/instances/{alias}/use-runtime moves it to the Launcher's.
	RuntimeUpdate bool   `json:"runtime_update,omitempty"`
	EnginePath    string `json:"engine_path"`
	Supervision   string `json:"supervision"`
	Autostart     bool   `json:"autostart"`
	Prepared      bool   `json:"prepared,omitempty"`
	State         State  `json:"state"`
	// Owned is false for an engine that was already running: the launcher shows it but does not stop it.
	Owned  bool   `json:"owned"`
	WebURL string `json:"web_url,omitempty"`
	// Browser is the associated browser that can give this page its local identity.
	Browser string `json:"browser,omitempty"`
	Error   string `json:"error,omitempty"`
	// Publication is none, current, obsolete (the interfaces changed since) or unknown.
	Publication string        `json:"publication"`
	Publishing  PublishStatus `json:"publishing"`
	// ChangedInterfaces names the interfaces edited, added or removed since the publication.
	ChangedInterfaces []string        `json:"changed_interfaces,omitempty"`
	Workspace         workspaceStatus `json:"workspace"`
}

type webUIInstances struct {
	Create       CreationDefaults   `json:"create"`
	Publish      PublishTools       `json:"publish_tools"`
	Editor       EditorTools        `json:"electron_editor"`
	SupervisorUp bool               `json:"supervisor_up"`
	Instances    []WebUIInstance    `json:"instances"`
	Remotes      []remoteDeployment `json:"remotes"`
}

func (ui *WebUI) listInstances(_ *http.Request) (any, int, error) {
	registry, err := ui.options.Store.List()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	result := webUIInstances{Instances: []WebUIInstance{}, Create: ui.options.Creation, Publish: ui.options.Publish, Editor: ui.options.Editor}
	result.Remotes, err = ui.options.Store.remotes(nil)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	instanceBrowsers := map[string]string{}
	if associations, associationErr := ui.options.Store.BrowserAssociations(); associationErr == nil {
		for _, association := range associations.Entries {
			for _, alias := range association.Instances {
				if instanceBrowsers[alias] == "" {
					instanceBrowsers[alias] = association.Browser
				}
			}
		}
	}
	statuses := map[string]Status{}
	if response, err := ui.call(LauncherControlRequest{Operation: "list"}); err == nil {
		result.SupervisorUp = true
		for _, status := range response.Statuses {
			statuses[status.Alias] = status
		}
	}
	for _, instance := range registry.Instances {
		item := WebUIInstance{Alias: instance.Alias, RootPath: instance.RootPath, RuntimePath: instance.RuntimePath,
			RuntimeID: instance.RuntimeID, RuntimeUpdate: ui.runtimeUpdateAvailable(instance), EnginePath: instance.EnginePath, Supervision: instance.Supervision,
			Autostart: instance.Autostart, Prepared: instance.Prepared != nil, State: "unknown", Browser: instanceBrowsers[instance.Alias],
			Publishing: ui.publisher.status(instance.Alias)}
		item.Publication, item.ChangedInterfaces = ui.publicationState(instance)
		if status, ok := statuses[instance.Alias]; ok {
			item.State, item.Owned, item.WebURL, item.Error = status.State, status.Owned, status.WebURL, status.Error
			item.Workspace = ui.workspaceStatus(instance.Alias, status)
		} else {
			item.Workspace = ui.workspaceStatus(instance.Alias, Status{})
		}
		result.Instances = append(result.Instances, item)
	}
	sort.Slice(result.Instances, func(i, j int) bool { return result.Instances[i].Alias < result.Instances[j].Alias })
	return result, 0, nil
}

func (ui *WebUI) call(request LauncherControlRequest) (LauncherControlResponse, error) {
	return CallLauncherControl(ui.options.DataDirectory, ui.options.ControlRuntimeDirectory, request)
}

// errOperationInProgress answers a user action on an instance while another operation holds it: the action is not
// queued, so it never runs minutes after the page gave up on it (review X2-08).
var errOperationInProgress = inProgress("another operation on this instance is in progress; try again when it finishes")

// tryEngineLock takes the instance's lock for a request handler, or says at once that it is busy (answered 423, so
// that it is not mistaken for a 409 conflict of the configuration).
func (ui *WebUI) tryEngineLock(alias string) (*sync.Mutex, error) {
	lock := ui.engineLock(alias)
	if !lock.TryLock() {
		return nil, errOperationInProgress
	}
	return lock, nil
}

func (ui *WebUI) engineLock(alias string) *sync.Mutex {
	lock, _ := ui.engineLocks.LoadOrStore(alias, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

func (ui *WebUI) control(r *http.Request) (any, int, error) {
	alias, action := r.PathValue("alias"), r.PathValue("action")
	if !validAlias(alias) {
		return nil, http.StatusBadRequest, errors.New("invalid alias")
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return nil, http.StatusNotFound, errors.New("unknown action")
	}
	lock, busy := ui.tryEngineLock(alias)
	if busy != nil {
		return nil, http.StatusLocked, busy
	}
	defer lock.Unlock()
	response, err := ui.call(LauncherControlRequest{Operation: action, Alias: alias})
	if err != nil {
		return nil, 0, err
	}
	return response.Status, 0, nil
}

func (ui *WebUI) changeAlias(r *http.Request) (any, int, error) {
	alias := r.PathValue("alias")
	if !validAlias(alias) {
		return nil, http.StatusBadRequest, errors.New("invalid alias")
	}
	request := LauncherControlRequest{Operation: "remove", Alias: alias}
	if r.Method == http.MethodPost {
		var body struct {
			Alias string `json:"alias"`
		}
		if err := decodeWebUIBody(r, &body); err != nil {
			return nil, http.StatusBadRequest, err
		}
		if !validAlias(body.Alias) {
			return nil, http.StatusBadRequest, errors.New("invalid new alias")
		}
		request.Operation, request.NewAlias = "rename", body.Alias
	}
	lock := ui.engineLock(alias)
	if !lock.TryLock() {
		return nil, http.StatusConflict, inProgress("wait for the current instance operation to finish")
	}
	defer lock.Unlock()
	ui.workspaceMu.Lock()
	defer ui.workspaceMu.Unlock()
	ui.deploymentMu.Lock()
	defer ui.deploymentMu.Unlock()
	if ui.workspaces[alias].State == "running" || ui.publisher.status(alias).State == "running" || ui.deployments[alias].Running {
		return nil, http.StatusConflict, inProgress("wait for the current instance operation to finish")
	}
	for _, job := range ui.deployments {
		if job.Running && job.sourceAlias == alias {
			return nil, http.StatusConflict, inProgress("wait for the remote publication to finish")
		}
	}
	response, err := ui.call(request)
	if err != nil {
		return nil, http.StatusConflict, err
	}
	if alias != request.NewAlias {
		delete(ui.workspaces, alias)
		delete(ui.deployments, alias)
		ui.publisher.clearStatus(alias)
	}
	if response.Instance == nil {
		return nil, http.StatusBadGateway, errors.New("launcher did not return the instance")
	}
	return map[string]string{"alias": response.Instance.Alias}, 0, nil
}

type webUIAddRequest struct {
	Alias       string `json:"alias"`
	Root        string `json:"root"`
	Engine      string `json:"engine"`
	Runtime     string `json:"runtime"`
	Supervision string `json:"supervision"`
	Autostart   bool   `json:"autostart"`
}

func (ui *WebUI) addInstance(r *http.Request) (any, int, error) {
	var request webUIAddRequest
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if request.Supervision == "" {
		request.Supervision = SupervisionManaged
	}
	if request.Engine == "" && request.Runtime == "" {
		// By default, the runtime package built by the setup (it can serve a web page), else the bare engine.
		if ui.options.Creation.runtime != "" {
			request.Runtime = ui.options.Creation.runtime
		} else if isFile(ui.options.Creation.engine) {
			request.Engine = ui.options.Creation.engine
		}
	}
	if (request.Engine == "") == (request.Runtime == "") {
		return nil, http.StatusBadRequest, errors.New("no engine found next to the launcher: give the runtime folder or the engine binary")
	}
	instance, err := ui.options.Store.Add(r.Context(), AddOptions{Alias: request.Alias, RootPath: request.Root,
		EnginePath: request.Engine, RuntimePath: request.Runtime, Supervision: request.Supervision, Autostart: request.Autostart})
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	return map[string]string{"alias": instance.Alias}, 0, nil
}

type webUILogs struct {
	Path  string   `json:"path,omitempty"`
	Lines []string `json:"lines"`
}

// logs returns the end of the most recent engine log of an instance, redacted again here
// because a running engine's log is only redacted when it is closed.
func (ui *WebUI) logs(r *http.Request) (any, int, error) {
	alias := r.PathValue("alias")
	if !validAlias(alias) {
		return nil, http.StatusBadRequest, errors.New("invalid alias")
	}
	directory := filepath.Join(ui.options.Store.Directory, "logs", alias)
	entries, err := os.ReadDir(directory)
	if errors.Is(err, fs.ErrNotExist) {
		return webUILogs{Lines: []string{}}, 0, nil
	}
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	var newest string
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".log") && entry.Name() > newest {
			newest = entry.Name()
		}
	}
	if newest == "" {
		return webUILogs{Lines: []string{}}, 0, nil
	}
	path := filepath.Join(directory, newest)
	file, err := os.Open(path)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	offset := int64(0)
	if info.Size() > webUILogTail {
		offset = info.Size() - webUILogTail
	}
	content := make([]byte, info.Size()-offset)
	if _, err := file.ReadAt(content, offset); err != nil && !errors.Is(err, io.EOF) {
		return nil, http.StatusInternalServerError, err
	}
	lines := strings.Split(strings.TrimRight(string(redactLauncherLog(content)), "\n"), "\n")
	if offset > 0 && len(lines) > 0 {
		lines = lines[1:] // the first line was cut
	}
	if len(lines) > webUILogMaxRows {
		lines = lines[len(lines)-webUILogMaxRows:]
	}
	return webUILogs{Path: path, Lines: lines}, 0, nil
}

type webUIDiagnoseRequest struct {
	// Name labels the peer in the report; optional.
	Name string `json:"name"`
	// Address is where the peer is reached: host, host:port or an https URL.
	Address string `json:"address"`
}

// diagnosisTarget turns what the owner typed into the base URL to probe: a bare host or
// host:port means https. Whatever else is wrong with it (http, a user, a query) is reported
// by the diagnosis itself, with its stable code.
func diagnosisTarget(address string) (string, error) {
	address = strings.TrimSpace(address)
	if address == "" || len(address) > 255 {
		return "", errors.New("an address is required")
	}
	for _, r := range address {
		if r <= 0x20 || r == 0x7f {
			return "", errors.New("the address contains a space or a control character")
		}
	}
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	return address, nil
}

// diagnose probes the availability of a peer: name resolution, connection, certificate and
// HTTP answer. It does not depend on any instance of this launcher and does not check the
// peer's key (the identity and signature steps are not implemented yet). One probe at a time.
func (ui *WebUI) diagnose(r *http.Request) (any, int, error) {
	var request webUIDiagnoseRequest
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	target, err := diagnosisTarget(request.Address)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	if request.Name == "" {
		request.Name = request.Address
	}
	if len(request.Name) > 128 || strings.ContainsAny(request.Name, "\r\n\x00") {
		return nil, http.StatusBadRequest, errors.New("invalid peer name")
	}
	if !ui.diagnosing.TryLock() {
		return nil, http.StatusTooManyRequests, inProgress("a diagnosis is already running")
	}
	defer ui.diagnosing.Unlock()
	return diagnostic.Run(r.Context(), diagnostic.Input{PeerID: request.Name, Target: target,
		TLS: ui.options.DiagnosisTLS, TrustSource: "system"}), 0, nil
}

// mcpTarget resolves the registered instance and the WebSocket address its engine published.
func (ui *WebUI) mcpTarget(alias string) (Instance, string, error) {
	if !validAlias(alias) {
		return Instance{}, "", errors.New("invalid alias")
	}
	instance, err := ui.options.Store.Get(alias)
	if err != nil {
		return Instance{}, "", err
	}
	response, err := ui.call(LauncherControlRequest{Operation: "status", Alias: alias})
	if err != nil || response.Status == nil {
		return Instance{}, "", errors.New("the supervisor does not answer")
	}
	if response.Status.State != StateReady {
		return Instance{}, "", errors.New("the instance is not ready")
	}
	return instance, response.Status.UIWebSocket, nil
}

func (ui *WebUI) mcpStates(r *http.Request) (any, int, error) {
	instance, address, err := ui.mcpTarget(r.PathValue("alias"))
	if err != nil {
		return nil, http.StatusConflict, err
	}
	lock := ui.engineLock(instance.Alias)
	if !lock.TryLock() {
		return nil, http.StatusConflict, inProgress("an MCP operation is already in progress")
	}
	defer lock.Unlock()
	states, err := ReadMCPStates(r.Context(), instance, address)
	if err != nil {
		return nil, 0, err
	}
	for i := range states {
		state := &states[i]
		if state.Name != "architect" || state.State != "running" {
			continue
		}
		state.URL = ""
		contextDir := filepath.Join(instance.RootPath, "mcp")
		endpoint, err := architectEndpoint(contextDir)
		if err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			err = checkArchitect(ctx, contextDir, endpoint)
			cancel()
		}
		if err != nil {
			state.Error = err.Error()
		} else {
			state.URL = endpoint
		}
	}
	return states, 0, nil
}

type webUIMCPRequest struct {
	Profile   string `json:"profile"`
	Action    string `json:"action"`
	Confirmed bool   `json:"confirmed"`
}

func (ui *WebUI) mcpSet(r *http.Request) (any, int, error) {
	var request webUIMCPRequest
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	instance, address, err := ui.mcpTarget(r.PathValue("alias"))
	if err != nil {
		return nil, http.StatusConflict, err
	}
	lock := ui.engineLock(instance.Alias)
	if !lock.TryLock() {
		return nil, http.StatusConflict, inProgress("an MCP operation is already in progress")
	}
	defer lock.Unlock()
	if err := SetMCP(r.Context(), instance, address, request.Profile, request.Action, request.Confirmed); err != nil {
		return nil, http.StatusBadGateway, err
	}
	if request.Profile == "architect" && request.Action == "stop" {
		ui.workspaceMu.Lock()
		if ui.workspaces[instance.Alias].State == "done" {
			delete(ui.workspaces, instance.Alias)
		}
		ui.workspaceMu.Unlock()
	}
	return map[string]bool{"ok": true}, 0, nil
}

type webUIAutostartRequest struct {
	Enabled bool `json:"enabled"`
}

// shutdown stops everything this launcher runs: the engines and web hosts of its managed instances, then the supervisor itself, which
// is the process that serves this page. The answer says which instances were running; the stopping follows it, since the page goes away.
func (ui *WebUI) shutdown(_ *http.Request) (any, int, error) {
	stopping := []string{}
	if response, err := ui.call(LauncherControlRequest{Operation: "list"}); err == nil {
		for _, status := range response.Statuses {
			if status.Owned && status.State != StateStopped {
				stopping = append(stopping, status.Alias)
			}
		}
	}
	if _, err := ui.call(LauncherControlRequest{Operation: "shutdown"}); err != nil {
		return nil, http.StatusServiceUnavailable, errors.New("the supervisor does not answer: it may already be stopped")
	}
	return map[string]any{"stopping": stopping}, 0, nil
}

func (ui *WebUI) setAutostart(r *http.Request) (any, int, error) {
	var request webUIAutostartRequest
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	instance, err := ui.options.Store.SetAutostart(r.PathValue("alias"), request.Enabled)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	return map[string]bool{"autostart": instance.Autostart}, 0, nil
}

func (ui *WebUI) publish(r *http.Request) (any, int, error) {
	var request struct {
		// Force publishes again although nothing changed.
		Force bool `json:"force"`
	}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	alias := r.PathValue("alias")
	if !validAlias(alias) {
		return nil, http.StatusBadRequest, errors.New("invalid alias")
	}
	lock, busy := ui.tryEngineLock(alias)
	if busy != nil {
		return nil, http.StatusLocked, busy
	}
	defer lock.Unlock()
	instance, err := ui.options.Store.Get(alias)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	if err := ui.startPublish(instance, request.Force); err != nil {
		return nil, http.StatusConflict, err
	}
	return ui.publisher.status(alias), 0, nil
}

func (ui *WebUI) useRuntimeHandler(r *http.Request) (any, int, error) {
	var request struct{}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	alias := r.PathValue("alias")
	if !validAlias(alias) {
		return nil, http.StatusBadRequest, errors.New("invalid alias")
	}
	lock, busy := ui.tryEngineLock(alias)
	if busy != nil {
		return nil, http.StatusLocked, busy
	}
	defer lock.Unlock()
	if err := ui.useRuntime(alias); err != nil {
		return nil, http.StatusBadRequest, err
	}
	return map[string]bool{"ok": true}, 0, nil
}
