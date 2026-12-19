// Package deploy ejecuta el ciclo de vida de los sitios: clonar, construir la imagen,
// levantar el contenedor nuevo, verificar que arranque y retirar el anterior.
package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"world/internal/config"
	"world/internal/docker"
	"world/internal/proxy"
	"world/internal/secret"
	"world/internal/store"
)

var ErrBusy = errors.New("ya hay un deploy en curso o en cola para este sitio")

const (
	labelSite       = "world.site"
	labelDeployment = "world.deployment"
	keepImages      = 2 // actual + anterior (para un futuro rollback)
)

type Engine struct {
	cfg config.Config
	st  *store.Store
	dc  *docker.Client
	box *secret.Box

	// Los deploys se hacen de a uno, en orden de llegada: varios builds a la vez agotan la CPU de un
	// servidor chico y terminan todos vencidos por tiempo.
	mu       sync.Mutex
	busy     map[int64]bool // sitios con un deploy en cola o en curso
	queue    []job          // en espera
	current  int64          // deploy en curso; 0 si no hay
	stopping bool           // el panel se está cerrando: no se toman más de la cola

	runJob func(job) // ejecuta un deploy (run; los tests lo reemplazan)

	cron *Cron // lo asigna NewCron; nil si no hay cron (tests)

	// AfterDeploy se llama tras cada deploy exitoso (ej. para volver a revisar la versión de PHP).
	AfterDeploy func(siteID int64)
}

// job es un deploy en la cola.
type job struct {
	deployID, siteID int64
	rename           string // nombre nuevo, si el deploy es para renombrar
}

// maxDeploy: tiempo máximo de un deploy, contado desde que empieza (no desde que entra a la cola).
const maxDeploy = 30 * time.Minute

// finishWait: plazo propio de los pasos finales, para que un build que consumió casi todo maxDeploy
// no deje dos versiones del sitio atendiendo a la vez.
const finishWait = 10 * time.Minute

// cronWait: cuánto espera un deploy "recreate" a que termine el cron en curso del sitio.
const cronWait = 5 * time.Minute

// startupLogLines: cuántas líneas de la salida del contenedor nuevo se copian al log del deploy.
const startupLogLines = 150

func New(cfg config.Config, st *store.Store, dc *docker.Client, box *secret.Box) *Engine {
	e := &Engine{cfg: cfg, st: st, dc: dc, box: box, busy: map[int64]bool{}}
	e.runJob = e.run
	return e
}

func (e *Engine) LogPath(deployID int64) string {
	return e.cfg.Path("deployments", fmt.Sprintf("%d.log", deployID))
}

// Start pone un deploy en la cola y devuelve su id; empieza al tiro si no hay otro en curso. source: store.SourceManual o store.SourceAuto.
func (e *Engine) Start(siteID int64, source string) (int64, error) {
	return e.start(siteID, source, "")
}

// Rename lanza un deploy que además cambia el nombre del sitio (ver rename.go).
func (e *Engine) Rename(siteID int64, newName string) (int64, error) {
	return e.start(siteID, store.SourceRename, newName)
}

func (e *Engine) start(siteID int64, source, rename string) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.busy[siteID] {
		return 0, ErrBusy
	}
	id, err := e.st.CreateDeployment(siteID, source)
	if err != nil {
		return 0, err
	}
	e.busy[siteID] = true
	e.queue = append(e.queue, job{id, siteID, rename})
	e.next()
	return id, nil
}

// next lanza el primer deploy de la cola si no hay otro en curso. Se llama con e.mu tomado.
func (e *Engine) next() {
	if e.current != 0 || e.stopping || len(e.queue) == 0 {
		return
	}
	j := e.queue[0]
	e.queue = e.queue[1:]
	e.current = j.deployID
	go func() {
		defer func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			delete(e.busy, j.siteID)
			e.current = 0
			e.next()
		}()
		e.runJob(j)
	}()
}

// Ahead devuelve cuántos deploys van antes de uno en cola, contando el que está en curso.
func (e *Engine) Ahead(deployID int64) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, j := range e.queue {
		if j.deployID == deployID {
			if e.current != 0 {
				i++
			}
			return i
		}
	}
	return 0
}

// Resume retoma los deploys que estaban en cola cuando el panel se detuvo. Los de renombrar se dan
// por fallidos (el nombre nuevo no queda guardado): el sitio sigue igual y se puede volver a pedir.
func (e *Engine) Resume() error {
	list, err := e.st.QueuedDeployments()
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, d := range list {
		if d.Source == store.SourceRename || e.busy[d.SiteID] {
			e.st.FinishDeployment(d.ID, store.DeployFailed, "", "interrumpido: el panel se reinició")
			continue
		}
		e.busy[d.SiteID] = true
		e.queue = append(e.queue, job{deployID: d.ID, siteID: d.SiteID})
	}
	e.next()
	return nil
}

// Stop deja de tomar deploys de la cola (el panel se está cerrando); siguen en espera para Resume.
func (e *Engine) Stop() {
	e.mu.Lock()
	e.stopping = true
	e.mu.Unlock()
}

func (e *Engine) run(j job) {
	deployID, siteID := j.deployID, j.siteID
	ctx, cancel := context.WithTimeout(context.Background(), maxDeploy)
	defer cancel()
	if err := e.st.StartDeployment(deployID); err != nil {
		log.Printf("deploy #%d: %v", deployID, err)
	}

	if err := os.MkdirAll(filepath.Dir(e.LogPath(deployID)), 0o700); err != nil {
		e.st.FinishDeployment(deployID, store.DeployFailed, "", err.Error())
		return
	}
	f, err := os.OpenFile(e.LogPath(deployID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		e.st.FinishDeployment(deployID, store.DeployFailed, "", err.Error())
		return
	}
	defer f.Close()
	lg := &logger{w: f}

	start := time.Now()
	sha, err := e.deploy(ctx, lg, deployID, siteID, j.rename)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("superó el máximo de %d minutos: %w", int(maxDeploy.Minutes()), err)
		}
		lg.Printf("\n✗ Deploy fallido: %v", err)
		e.st.FinishDeployment(deployID, store.DeployFailed, sha, err.Error())
		return
	}
	lg.Printf("\n✓ Deploy completado en %s", time.Since(start).Round(time.Second))
	e.st.FinishDeployment(deployID, store.DeploySuccess, sha, "")
	if e.AfterDeploy != nil {
		e.AfterDeploy(siteID)
	}
}

func (e *Engine) deploy(ctx context.Context, lg *logger, deployID, siteID int64, rename string) (string, error) {
	site, err := e.st.Site(siteID)
	if err != nil {
		return "", err
	}
	// Al renombrar, la imagen, el contenedor, sus labels y los volúmenes se crean con el nombre nuevo;
	// en la base de world el nombre cambia recién cuando el contenedor nuevo quedó funcionando.
	oldName := site.Name
	if rename != "" {
		lg.Step(fmt.Sprintf("Renombrando %s → %s", oldName, rename))
		if err := e.renameCheck(ctx, site, rename); err != nil {
			return "", err
		}
		site.Name = rename
	}

	// 1. Clonar
	work := e.cfg.Path("builds", fmt.Sprintf("%s-%d", site.Name, deployID))
	os.RemoveAll(work)
	defer os.RemoveAll(work)

	lg.Step(fmt.Sprintf("Clonando %s (rama %s)", site.RepoURL, site.Branch))
	gitEnv, err := e.gitEnv(site)
	if err != nil {
		return "", err
	}
	if err := e.exec(ctx, lg, "", gitEnv, "git", "clone", "--depth", "1", "--single-branch",
		"--branch", site.Branch, site.RepoURL, work); err != nil {
		hint := ""
		if site.UsesSSH() {
			hint = " (revisa que la deploy key esté agregada en el repo de GitHub)"
		}
		return "", fmt.Errorf("git clone falló%s: %w", hint, err)
	}
	out, _ := exec.CommandContext(ctx, "git", "-C", work, "rev-parse", "HEAD").Output()
	sha := strings.TrimSpace(string(out))
	lg.Printf("Commit: %s", sha)

	// 2. Construir la imagen
	dockerfile, err := prepareBuild(site, work, lg)
	if err != nil {
		return sha, err
	}
	image := fmt.Sprintf("world/%s:%d", site.Name, deployID)
	lg.Step("Construyendo imagen " + image)
	// --pull: las imágenes base (serversideup/php, node, nginx…) se publican de nuevo con cada parche de
	// seguridad bajo el mismo tag; sin esto Docker usaría la copia local que bajó la primera vez.
	if err := e.exec(ctx, lg, work, []string{"DOCKER_BUILDKIT=1"}, "docker", "build", "--pull",
		"--progress=plain", "-t", image, "-f", dockerfile, "."); err != nil {
		return sha, fmt.Errorf("docker build falló: %w", err)
	}
	os.RemoveAll(work)

	// 3. Levantar el contenedor nuevo (el anterior sigue atendiendo mientras tanto)
	env, err := e.containerEnv(site)
	if err != nil {
		return sha, err
	}
	undo := func() {}
	if rename != "" {
		if undo, err = e.renameSwitch(ctx, lg, site, oldName); err != nil {
			return sha, err
		}
	}
	if rename == "" && site.Recreate() {
		release, err := e.recreateStop(ctx, lg, site)
		if err != nil {
			return sha, err
		}
		defer release.resume()
		undo = release.restart
	}
	lg.Step("Iniciando contenedor")
	name := fmt.Sprintf("world-%s-%d", site.Name, deployID)
	id, err := e.dc.ContainerCreate(ctx, name, containerConfig(site, image, env, deployID))
	if err != nil {
		undo()
		return sha, err
	}
	// Si el deploy venció, igual hay que quitar el contenedor nuevo: por eso no se usa ctx.
	discard := func() {
		dctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := e.dc.ContainerRemove(dctx, id); err != nil {
			lg.Printf("No se pudo eliminar %s: %v", name, err)
		}
	}
	if err := e.dc.ContainerStart(ctx, id); err != nil {
		discard()
		undo()
		return sha, err
	}
	if err := e.waitHealthy(ctx, lg, id); err != nil {
		if logs, lerr := e.dc.ContainerLogs(ctx, id, 80); lerr == nil {
			lg.Printf("\n--- Últimas líneas del contenedor ---\n%s", logs)
		}
		discard()
		undo()
		return sha, err
	}
	// Desde aquí la versión nueva ya atiende: lo que falta tiene su propio plazo.
	ctx, cancel := context.WithTimeout(context.Background(), finishWait)
	defer cancel()
	// Lo que el contenedor escribió al iniciar (ej. migrate y optimize de Laravel) queda en el log del deploy.
	if logs, lerr := e.dc.ContainerLogs(ctx, id, startupLogLines); lerr == nil && strings.TrimSpace(logs) != "" {
		lg.Printf("\n--- Salida del contenedor al iniciar ---\n%s", strings.TrimRight(logs, "\n"))
	}
	if rename != "" {
		if err := e.st.RenameSite(site.ID, rename); err != nil {
			e.dc.ContainerStop(ctx, id, 15*time.Second)
			discard()
			undo()
			return sha, err
		}
		lg.Printf("Nombre cambiado en world: %s → %s", oldName, rename)
	}

	// 4. Retirar la versión anterior. La imagen se anota antes: si retirar falla, world ya sabe cuál rige.
	if err := e.st.SetSiteImage(site.ID, image); err != nil {
		return sha, err
	}
	lg.Step("Retirando versión anterior")
	olds, err := e.dc.ContainersByLabel(ctx, labelSite+"="+site.Name)
	if err != nil {
		return sha, err
	}
	for _, c := range olds {
		if c.ID == id {
			continue
		}
		e.dc.ContainerStop(ctx, c.ID, site.StopWait())
		if err := e.dc.ContainerRemove(ctx, c.ID); err != nil {
			lg.Printf("No se pudo eliminar %s: %v", c.ID[:12], err)
			continue
		}
		lg.Printf("Eliminado %s", strings.Join(c.Names, ","))
	}
	e.pruneImages(ctx, lg, site.Name)
	if rename != "" {
		e.renameCleanup(ctx, lg, site, oldName)
	}
	return sha, nil
}

func containerConfig(site *store.Site, image string, env []string, deployID int64) docker.ContainerConfig {
	labels := map[string]string{
		labelSite:       site.Name,
		labelDeployment: strconv.FormatInt(deployID, 10),
	}
	for k, v := range TraefikLabels(site) {
		labels[k] = v
	}
	var binds []string
	for _, path := range site.PersistPaths {
		binds = append(binds, VolumeName(site.Name, path)+":"+path)
	}
	cfg := docker.ContainerConfig{
		Image:        image,
		Env:          env,
		Labels:       labels,
		ExposedPorts: map[string]struct{}{fmt.Sprintf("%d/tcp", site.InternalPort()): {}},
		HostConfig: docker.HostConfig{
			Binds:         binds,
			RestartPolicy: docker.RestartPolicy{Name: "unless-stopped"},
			Memory:        int64(site.MemoryMB) << 20,
			NanoCPUs:      int64(site.CPUs * 1e9),
		},
		NetworkingConfig: &docker.NetworkingConfig{EndpointsConfig: map[string]docker.EndpointSettings{proxy.Network: {}}},
	}
	return cfg
}

// VolumeName es el volumen de Docker donde se guarda una carpeta persistente del sitio.
// Ej: ("tienda", "/var/www/html/storage") → "world-tienda-var-www-html-storage".
// Los volúmenes no se borran al eliminar el sitio: los datos se conservan.
func VolumeName(site, path string) string {
	slug := strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' {
			return r
		}
		return '-'
	}, path), "-.")
	return "world-" + site + "-" + slug
}

func hostRule(domains []string) string {
	rules := make([]string, len(domains))
	for i, d := range domains {
		rules[i] = "Host(`" + d + "`)"
	}
	return strings.Join(rules, " || ")
}

// TraefikLabels genera las labels que Traefik lee para enrutar los dominios del sitio con HTTPS.
// Los alias que redirigen (todos con RedirectAliases, o los de RedirectDomains) responden 301 al principal.
func TraefikLabels(site *store.Site) map[string]string {
	if len(site.Domains) == 0 {
		return nil
	}
	r := "site-" + site.Name
	served := site.Served()
	labels := map[string]string{
		"traefik.enable":                                           "true",
		"traefik.docker.network":                                   proxy.Network,
		"traefik.http.routers." + r + ".rule":                      hostRule(served),
		"traefik.http.routers." + r + ".entrypoints":               "websecure",
		"traefik.http.routers." + r + ".tls.certresolver":          proxy.CertResolver,
		"traefik.http.routers." + r + ".service":                   r,
		"traefik.http.services." + r + ".loadbalancer.server.port": strconv.Itoa(site.InternalPort()),
	}
	if aliases := site.Redirected(); len(aliases) > 0 {
		a, mw := r+"-alias", r+"-redirect"
		labels["traefik.http.routers."+a+".rule"] = hostRule(aliases)
		labels["traefik.http.routers."+a+".entrypoints"] = "websecure"
		labels["traefik.http.routers."+a+".tls.certresolver"] = proxy.CertResolver
		labels["traefik.http.routers."+a+".middlewares"] = mw
		labels["traefik.http.routers."+a+".service"] = r
		labels["traefik.http.middlewares."+mw+".redirectregex.regex"] = `^https?://[^/]+(.*)$`
		labels["traefik.http.middlewares."+mw+".redirectregex.replacement"] = "https://" + site.PrimaryDomain() + "${1}"
		labels["traefik.http.middlewares."+mw+".redirectregex.permanent"] = "true"
	}
	return labels
}

func (e *Engine) containerEnv(site *store.Site) ([]string, error) {
	var defaults []string
	if site.Kind == store.KindPHP {
		defaults = append(defaults, "PHP_OPCACHE_ENABLE=1", "LOG_CHANNEL=stderr")
		if site.Autorun {
			defaults = append(defaults, "AUTORUN_ENABLED=true")
		}
	}
	plain, err := e.box.OpenString(site.EnvEnc)
	if err != nil {
		return nil, fmt.Errorf("descifrando variables de ambiente: %w", err)
	}
	vars, err := ParseEnv(plain)
	if err != nil {
		return nil, err
	}
	return mergeEnv(defaults, vars), nil
}

// waitHealthy espera a que el contenedor quede estable (o "healthy" si la imagen define health check).
func (e *Engine) waitHealthy(ctx context.Context, lg *logger, id string) error {
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		info, err := e.dc.ContainerInspect(ctx, id)
		if err != nil {
			return err
		}
		st := info.State
		if !st.Running || st.Restarting || info.RestartCount > 0 {
			reason := fmt.Sprintf("código de salida %d", st.ExitCode)
			if st.OOMKilled {
				reason = "sin memoria (OOM): sube el límite de RAM del sitio"
			}
			return fmt.Errorf("el contenedor se detuvo al arrancar: %s", reason)
		}
		if st.Health != nil {
			switch st.Health.Status {
			case "healthy":
				lg.Printf("Health check OK")
				return nil
			case "unhealthy":
				return errors.New("el health check del contenedor falló")
			}
		} else if time.Since(info.StartedAt()) > 8*time.Second {
			lg.Printf("Contenedor estable")
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return errors.New("el contenedor no quedó saludable en 2 minutos")
}

func (e *Engine) pruneImages(ctx context.Context, lg *logger, siteName string) {
	imgs, err := e.dc.ImagesByReference(ctx, "world/"+siteName)
	if err != nil {
		return
	}
	sort.Slice(imgs, func(i, j int) bool { return imgs[i].Created > imgs[j].Created })
	for i, img := range imgs {
		if i < keepImages {
			continue
		}
		for _, tag := range img.RepoTags {
			if err := e.dc.ImageRemove(ctx, tag); err == nil {
				lg.Printf("Imagen antigua eliminada: %s", tag)
			}
		}
	}
}

func (e *Engine) writeDeployKey(site *store.Site) (string, error) {
	key, err := e.box.Open(site.DeployKeyEnc)
	if err != nil || len(key) == 0 {
		return "", errors.New("el sitio no tiene una deploy key válida")
	}
	dir := e.cfg.Path("sites", site.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "deploy_key")
	return path, os.WriteFile(path, key, 0o600)
}

// gitEnv arma el entorno de git para el sitio: sin prompts y, si el repo es privado, con su deploy key.
func (e *Engine) gitEnv(site *store.Site) ([]string, error) {
	env := []string{"GIT_TERMINAL_PROMPT=0"}
	if !site.UsesSSH() {
		return env, nil
	}
	keyPath, err := e.writeDeployKey(site)
	if err != nil {
		return nil, err
	}
	return append(env, "GIT_SSH_COMMAND=ssh -i "+shellQuote(keyPath)+
		" -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="+shellQuote(e.cfg.Path("known_hosts"))), nil
}

// RemoteHead consulta el último commit de la rama del sitio sin descargar el repo (git ls-remote).
func (e *Engine) RemoteHead(ctx context.Context, site *store.Site) (string, error) {
	env, err := e.gitEnv(site)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--heads", site.RepoURL, "refs/heads/"+site.Branch)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		return "", fmt.Errorf("git ls-remote: %v: %s", err, msg)
	}
	sha, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\t")
	if len(sha) < 40 {
		return "", fmt.Errorf("la rama %q no existe en el repositorio", site.Branch)
	}
	return sha, nil
}

// shellQuote: GIT_SSH_COMMAND lo interpreta una shell, así que las rutas van entre comillas simples.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (e *Engine) exec(ctx context.Context, lg *logger, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = lg
	cmd.Stderr = lg
	return cmd.Run()
}

// --- Control de sitios ---

// Containers devuelve los contenedores de cada sitio, indexados por nombre de sitio.
// Si un sitio tiene varios (en medio de un deploy), queda primero el que está corriendo.
func (e *Engine) Containers(ctx context.Context) (map[string]docker.ContainerSummary, error) {
	list, err := e.dc.ContainersByLabel(ctx, labelSite)
	if err != nil {
		return nil, err
	}
	out := map[string]docker.ContainerSummary{}
	for _, c := range list {
		name := c.Labels[labelSite]
		if prev, ok := out[name]; ok && prev.State == "running" {
			continue
		}
		out[name] = c
	}
	return out, nil
}

// Control ejecuta start/stop/restart sobre los contenedores del sitio.
func (e *Engine) Control(ctx context.Context, site *store.Site, action string) error {
	list, err := e.dc.ContainersByLabel(ctx, labelSite+"="+site.Name)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return errors.New("el sitio no tiene contenedor: haz un deploy primero")
	}
	for _, c := range list {
		switch action {
		case "start":
			err = e.dc.ContainerStart(ctx, c.ID)
		case "stop":
			err = e.dc.ContainerStop(ctx, c.ID, site.StopWait())
		case "restart":
			err = e.dc.ContainerRestart(ctx, c.ID, site.StopWait())
		default:
			return fmt.Errorf("acción desconocida: %s", action)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) Logs(ctx context.Context, site *store.Site, tail int) (string, error) {
	cs, err := e.Containers(ctx)
	if err != nil {
		return "", err
	}
	c, ok := cs[site.Name]
	if !ok {
		return "", errors.New("el sitio no tiene contenedor")
	}
	return e.dc.ContainerLogs(ctx, c.ID, tail)
}

// Remove elimina contenedores, imágenes y archivos del sitio (no toca la base de datos del panel).
func (e *Engine) Remove(ctx context.Context, site *store.Site) error {
	list, err := e.dc.ContainersByLabel(ctx, labelSite+"="+site.Name)
	if err != nil {
		return err
	}
	for _, c := range list {
		if err := e.dc.ContainerRemove(ctx, c.ID); err != nil {
			return err
		}
	}
	if imgs, err := e.dc.ImagesByReference(ctx, "world/"+site.Name); err == nil {
		for _, img := range imgs {
			for _, tag := range img.RepoTags {
				e.dc.ImageRemove(ctx, tag)
			}
		}
	}
	return os.RemoveAll(e.cfg.Path("sites", site.Name))
}

type logger struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *logger) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (l *logger) Printf(format string, a ...any) { fmt.Fprintf(l, format+"\n", a...) }

func (l *logger) Step(s string) { l.Printf("\n==> %s", s) }
