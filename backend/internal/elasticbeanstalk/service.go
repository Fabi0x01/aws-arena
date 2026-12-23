package elasticbeanstalk

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindApp     = "eb_app"
	kindVersion = "eb_version"
	kindEnv     = "eb_env"
	kindEvent   = "eb_event"
	ebXMLNS     = "http://elasticbeanstalk.amazonaws.com/docs/2010-12-01/"
)

var defaultSolutionStacks = []string{
	"64bit Amazon Linux 2023 v4.3.0 running Node.js 20",
	"64bit Amazon Linux 2023 v4.3.0 running Python 3.12",
	"64bit Amazon Linux 2023 v4.3.0 running Go 1",
	"64bit Amazon Linux 2023 v4.1.0 running Docker",
	"64bit Amazon Linux 2023 v4.3.0 running Nginx",
}

type Application struct {
	ApplicationArn  string `json:"ApplicationArn"`
	ApplicationName string `json:"ApplicationName"`
	Description     string `json:"Description"`
	DateCreated     string `json:"DateCreated"`
	DateUpdated     string `json:"DateUpdated"`
}

type ApplicationVersion struct {
	ApplicationVersionArn string `json:"ApplicationVersionArn"`
	ApplicationName       string `json:"ApplicationName"`
	VersionLabel          string `json:"VersionLabel"`
	Description           string `json:"Description"`
	S3Bucket              string `json:"S3Bucket,omitempty"`
	S3Key                 string `json:"S3Key,omitempty"`
	Status                string `json:"Status"`
	DateCreated           string `json:"DateCreated"`
	DateUpdated           string `json:"DateUpdated"`
}

type OptionSetting struct {
	Namespace  string `json:"Namespace"`
	OptionName string `json:"OptionName"`
	Value      string `json:"Value"`
}

type Environment struct {
	EnvironmentName   string          `json:"EnvironmentName"`
	EnvironmentId     string          `json:"EnvironmentId"`
	EnvironmentArn    string          `json:"EnvironmentArn"`
	ApplicationName   string          `json:"ApplicationName"`
	VersionLabel      string          `json:"VersionLabel"`
	SolutionStackName string          `json:"SolutionStackName"`
	Description       string          `json:"Description"`
	Status            string          `json:"Status"`
	Health            string          `json:"Health"`
	HealthStatus      string          `json:"HealthStatus"`
	CNAME             string          `json:"CNAME"`
	EndpointURL       string          `json:"EndpointURL"`
	TierName          string          `json:"TierName"`
	DateCreated       string          `json:"DateCreated"`
	DateUpdated       string          `json:"DateUpdated"`
	OptionSettings    []OptionSetting `json:"OptionSettings,omitempty"`
	Image             string          `json:"_image,omitempty"`
	ContainerID       string          `json:"_containerId,omitempty"`
	HostPort          int             `json:"_hostPort,omitempty"`
	SessionID         string          `json:"_sessionId,omitempty"`
	AccountID         string          `json:"_accountId,omitempty"`
	Region            string          `json:"_region,omitempty"`
}

type Event struct {
	EventId         string `json:"EventId"`
	EventDate       string `json:"EventDate"`
	Message         string `json:"Message"`
	ApplicationName string `json:"ApplicationName,omitempty"`
	EnvironmentName string `json:"EnvironmentName,omitempty"`
	VersionLabel    string `json:"VersionLabel,omitempty"`
	Severity        string `json:"Severity"`
}

type Service struct {
	db            *db.Store
	docker        dockerctl.Client
	mu            sync.RWMutex
	activeSession func() string
	gw            http.Handler
	seedCaller    func(sid string) *sts.CallerIdentity
}

func NewService(d *db.Store, docker dockerctl.Client) *Service {
	return &Service{db: d, docker: docker}
}

func (s *Service) SetGateway(gw http.Handler, seedCaller func(sid string) *sts.CallerIdentity) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedCaller
	s.mu.Unlock()
}

func (s *Service) SetActiveSessionFunc(fn func() string) {
	s.mu.Lock()
	s.activeSession = fn
	s.mu.Unlock()
}

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `
		DELETE FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id)
}

func listTyped[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *Service) recordEvent(ctx context.Context, sid, acct, reg, app, env, ver, severity, msg string) {
	id := "ev-" + randID(6)
	ev := Event{
		EventId:         id,
		EventDate:       time.Now().UTC().Format(time.RFC3339),
		Message:         msg,
		ApplicationName: app,
		EnvironmentName: env,
		VersionLabel:    ver,
		Severity:        severity,
	}
	_ = s.put(ctx, sid, acct, reg, kindEvent, fmt.Sprintf("%d-%s", time.Now().UTC().UnixNano(), id), ev)
}

func parseParams(r *http.Request, p *gateway.ParsedRequest) url.Values {
	vals := url.Values{}
	if len(p.RawBody) > 0 {
		if q, err := url.ParseQuery(string(p.RawBody)); err == nil {
			for k, vs := range q {
				vals[k] = vs
			}
		}
	}
	for k, vs := range r.URL.Query() {
		if _, ok := vals[k]; !ok {
			vals[k] = vs
		}
	}
	return vals
}

func parseMemberList(vals url.Values, prefix string) []string {
	type indexed struct {
		idx string
		val string
	}
	var out []indexed
	for k, vs := range vals {
		if strings.HasPrefix(k, prefix+".member.") && len(vs) > 0 && vs[0] != "" {
			out = append(out, indexed{idx: strings.TrimPrefix(k, prefix+".member."), val: vs[0]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].idx < out[j].idx })
	res := make([]string, 0, len(out))
	for _, it := range out {
		res = append(res, it.val)
	}
	return res
}

func parseOptionSettings(vals url.Values) []OptionSetting {
	m := map[string]*OptionSetting{}
	for k, vs := range vals {
		if !strings.HasPrefix(k, "OptionSettings.member.") || len(vs) == 0 {
			continue
		}
		rest := strings.TrimPrefix(k, "OptionSettings.member.")
		parts := strings.SplitN(rest, ".", 2)
		if len(parts) != 2 {
			continue
		}
		osItem, ok := m[parts[0]]
		if !ok {
			osItem = &OptionSetting{}
			m[parts[0]] = osItem
		}
		switch parts[1] {
		case "Namespace":
			osItem.Namespace = vs[0]
		case "OptionName":
			osItem.OptionName = vs[0]
		case "Value":
			osItem.Value = vs[0]
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]OptionSetting, 0, len(keys))
	for _, k := range keys {
		out = append(out, *m[k])
	}
	return out
}

func resolveContainerImage(solutionStack string, opts []OptionSetting) string {
	for _, o := range opts {
		if (o.Namespace == "aws:arena:image" || strings.EqualFold(o.OptionName, "Image")) && strings.TrimSpace(o.Value) != "" {
			return strings.TrimSpace(o.Value)
		}
	}
	ls := strings.ToLower(solutionStack)
	switch {
	case strings.Contains(ls, "node"):
		return "node:20-alpine"
	case strings.Contains(ls, "python"):
		return "python:3.12-alpine"
	case strings.Contains(ls, "go"):
		return "golang:1.22-alpine"
	case strings.Contains(ls, "nginx"), strings.Contains(ls, "docker"):
		return "nginx:alpine"
	default:
		return "nginx:alpine"
	}
}

func freeLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func (s *Service) isFakeDocker() bool {
	_, ok := s.docker.(*dockerctl.FakeClient)
	return ok
}

func (s *Service) startEnvContainer(ctx context.Context, env *Environment) error {
	if s.docker == nil {
		return nil
	}
	port, err := freeLocalPort()
	if err != nil {
		return err
	}
	img := env.Image
	if img == "" {
		img = "nginx:alpine"
	}
	if !s.isFakeDocker() && !s.docker.ImageExists(ctx, img) {
		if pErr := s.docker.PullImage(ctx, img, ""); pErr != nil {
			return pErr
		}
	}
	containerPort := "80/tcp"
	envList := []string{
		"PORT=" + strings.TrimSuffix(containerPort, "/tcp"),
		"AWS_REGION=" + env.Region,
		"EB_APP_NAME=" + env.ApplicationName,
		"EB_ENV_NAME=" + env.EnvironmentName,
	}
	for _, o := range env.OptionSettings {
		if strings.EqualFold(o.OptionName, "PORT") && o.Value != "" {
			containerPort = strings.TrimSpace(o.Value) + "/tcp"
			envList[0] = "PORT=" + strings.TrimSpace(o.Value)
		}
		if o.Namespace == "aws:elasticbeanstalk:application:environment" && strings.TrimSpace(o.OptionName) != "" {
			envList = append(envList, strings.TrimSpace(o.OptionName)+"="+o.Value)
		}
	}
	var binds []string
	if bundleDir := s.fetchAndExtractSourceBundle(ctx, env); bundleDir != "" {
		mountTarget := "/var/app/current"
		if strings.Contains(strings.ToLower(img), "nginx") {
			mountTarget = "/usr/share/nginx/html"
		}
		binds = append(binds, bundleDir+":"+mountTarget)
	}
	cid, err := s.docker.RunContainer(ctx, dockerctl.ContainerSpec{
		Name:  "eb-" + env.EnvironmentId,
		Image: img,
		Env:   envList,
		Binds: binds,
		Labels: map[string]string{
			"aws-arena.session": env.SessionID,
			"aws-arena.role":    "elasticbeanstalk",
			"aws-arena.env-id":  env.EnvironmentId,
		},
		PortBindings: map[string]string{
			containerPort: fmt.Sprintf("127.0.0.1:%d", port),
		},
	})
	if err != nil {
		return err
	}
	env.ContainerID = cid
	env.HostPort = port
	return nil
}

func (s *Service) fetchAndExtractSourceBundle(ctx context.Context, env *Environment) string {
	s.mu.RLock()
	gw, sc := s.gw, s.seedCaller
	s.mu.RUnlock()
	if gw == nil || sc == nil || env.VersionLabel == "" {
		return ""
	}
	var ver ApplicationVersion
	if !s.get(ctx, env.SessionID, env.AccountID, env.Region, kindVersion, env.ApplicationName+"/"+env.VersionLabel, &ver) {
		return ""
	}
	if ver.S3Bucket == "" || ver.S3Key == "" {
		return ""
	}
	caller := sc(env.SessionID)
	if caller == nil {
		return ""
	}
	req := httptest.NewRequest(http.MethodGet, "/"+url.PathEscape(ver.S3Bucket)+"/"+strings.TrimPrefix(ver.S3Key, "/"), nil).WithContext(ctx)
	gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, env.Region, "s3", time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	if rr.Code >= 400 || rr.Body.Len() == 0 {
		return ""
	}
	zr, err := zip.NewReader(bytes.NewReader(rr.Body.Bytes()), int64(rr.Body.Len()))
	if err != nil {
		return ""
	}
	dir, err := os.MkdirTemp("", "eb-bundle-"+env.EnvironmentId+"-*")
	if err != nil {
		return ""
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.Contains(f.Name, "..") {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(rc, 32<<20))
		_ = rc.Close()
		_ = os.WriteFile(target, data, 0o600)
	}
	return dir
}

func (s *Service) stopEnvContainer(ctx context.Context, env *Environment) {
	if s.docker == nil || env.ContainerID == "" {
		return
	}
	_ = s.docker.StopRemoveContainer(ctx, env.ContainerID)
	env.ContainerID = ""
	env.HostPort = 0
}

func (s *Service) StopSession(ctx context.Context, sid string) error {
	if s.docker == nil || s.db == nil {
		return nil
	}
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM dataplane_resources WHERE session_id=? AND kind=?`, sid, kindEnv)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var env Environment
			if json.Unmarshal([]byte(raw), &env) == nil && env.ContainerID != "" {
				_ = s.docker.StopRemoveContainer(ctx, env.ContainerID)
			}
		}
	}
	return nil
}

func (s *Service) ServeEB(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if !strings.HasSuffix(host, ".eb.ingress.localhost") {
		http.Error(w, "invalid elastic beanstalk host", http.StatusBadRequest)
		return
	}
	envName := strings.TrimSuffix(host, ".eb.ingress.localhost")
	s.mu.RLock()
	getSID := s.activeSession
	s.mu.RUnlock()
	sid := ""
	if getSID != nil {
		sid = getSID()
	}
	if sid == "" || s.db == nil {
		http.Error(w, "no active session", http.StatusServiceUnavailable)
		return
	}
	rows, err := s.db.ReadDB().QueryContext(r.Context(), `
		SELECT data_json FROM dataplane_resources WHERE session_id=? AND kind=?`, sid, kindEnv)
	if err != nil {
		http.Error(w, "environment lookup failed", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var matched *Environment
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var env Environment
			if json.Unmarshal([]byte(raw), &env) == nil {
				if strings.EqualFold(env.EnvironmentName, envName) && env.Status != "Terminated" {
					cp := env
					matched = &cp
					break
				}
			}
		}
	}
	if matched == nil {
		http.Error(w, "Elastic Beanstalk environment not found: "+envName, http.StatusNotFound)
		return
	}
	if matched.HostPort <= 0 {
		http.Error(w, "Elastic Beanstalk environment container not running", http.StatusBadGateway)
		return
	}
	target, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", matched.HostPort))
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.ErrorHandler = func(rw http.ResponseWriter, _ *http.Request, err error) {
		http.Error(rw, fmt.Sprintf("Elastic Beanstalk target unavailable: %v", err), http.StatusBadGateway)
	}
	rp.ServeHTTP(w, r)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	vals := parseParams(r, p)
	now := time.Now().UTC().Format(time.RFC3339)

	switch p.Operation {
	case "CreateApplication":
		name := strings.TrimSpace(vals.Get("ApplicationName"))
		if name == "" {
			writeXMLError(w, http.StatusBadRequest, "InvalidParameterValue", "ApplicationName is required")
			return true
		}
		var existing Application
		if s.get(ctx, sid, acct, reg, kindApp, name, &existing) {
			writeXMLError(w, http.StatusBadRequest, "InvalidParameterValue", "Application "+name+" already exists.")
			return true
		}
		app := Application{
			ApplicationArn:  fmt.Sprintf("arn:aws:elasticbeanstalk:%s:%s:application/%s", reg, acct, name),
			ApplicationName: name,
			Description:     vals.Get("Description"),
			DateCreated:     now,
			DateUpdated:     now,
		}
		_ = s.put(ctx, sid, acct, reg, kindApp, name, app)
		s.recordEvent(ctx, sid, acct, reg, name, "", "", "INFO", "Created application "+name)
		writeXML(w, "CreateApplication", "<Application>"+renderAppXML(app)+"</Application>")
		return true

	case "DescribeApplications":
		filter := parseMemberList(vals, "ApplicationNames")
		filterSet := toSet(filter)
		apps := listTyped[Application](ctx, s, sid, acct, reg, kindApp)
		var b strings.Builder
		b.WriteString("<Applications>")
		for _, app := range apps {
			if len(filterSet) > 0 && !filterSet[app.ApplicationName] {
				continue
			}
			b.WriteString("<member>" + renderAppXML(app) + "</member>")
		}
		b.WriteString("</Applications>")
		writeXML(w, "DescribeApplications", b.String())
		return true

	case "DeleteApplication":
		name := strings.TrimSpace(vals.Get("ApplicationName"))
		force := strings.EqualFold(vals.Get("TerminateEnvByForce"), "true")
		envs := listTyped[Environment](ctx, s, sid, acct, reg, kindEnv)
		for _, env := range envs {
			if env.ApplicationName == name && env.Status != "Terminated" {
				if !force {
					writeXMLError(w, http.StatusBadRequest, "OperationInProgressException", "Application has running environments; pass TerminateEnvByForce=true")
					return true
				}
				s.stopEnvContainer(ctx, &env)
				s.del(ctx, sid, acct, reg, kindEnv, env.EnvironmentId)
			}
		}
		s.del(ctx, sid, acct, reg, kindApp, name)
		s.recordEvent(ctx, sid, acct, reg, name, "", "", "INFO", "Deleted application "+name)
		writeXML(w, "DeleteApplication", "")
		return true

	case "CreateApplicationVersion":
		appName := strings.TrimSpace(vals.Get("ApplicationName"))
		label := strings.TrimSpace(vals.Get("VersionLabel"))
		if appName == "" || label == "" {
			writeXMLError(w, http.StatusBadRequest, "InvalidParameterValue", "ApplicationName and VersionLabel are required")
			return true
		}
		var app Application
		if !s.get(ctx, sid, acct, reg, kindApp, appName, &app) {
			app = Application{
				ApplicationArn:  fmt.Sprintf("arn:aws:elasticbeanstalk:%s:%s:application/%s", reg, acct, appName),
				ApplicationName: appName,
				DateCreated:     now,
				DateUpdated:     now,
			}
			_ = s.put(ctx, sid, acct, reg, kindApp, appName, app)
		}
		ver := ApplicationVersion{
			ApplicationVersionArn: fmt.Sprintf("arn:aws:elasticbeanstalk:%s:%s:applicationversion/%s/%s", reg, acct, appName, label),
			ApplicationName:       appName,
			VersionLabel:          label,
			Description:           vals.Get("Description"),
			S3Bucket:              vals.Get("SourceBundle.S3Bucket"),
			S3Key:                 vals.Get("SourceBundle.S3Key"),
			Status:                "PROCESSED",
			DateCreated:           now,
			DateUpdated:           now,
		}
		_ = s.put(ctx, sid, acct, reg, kindVersion, appName+"/"+label, ver)
		s.recordEvent(ctx, sid, acct, reg, appName, "", label, "INFO", "Created application version "+label)
		writeXML(w, "CreateApplicationVersion", "<ApplicationVersion>"+renderVersionXML(ver)+"</ApplicationVersion>")
		return true

	case "DescribeApplicationVersions":
		appName := strings.TrimSpace(vals.Get("ApplicationName"))
		labels := toSet(parseMemberList(vals, "VersionLabels"))
		vers := listTyped[ApplicationVersion](ctx, s, sid, acct, reg, kindVersion)
		var b strings.Builder
		b.WriteString("<ApplicationVersions>")
		for _, v := range vers {
			if appName != "" && v.ApplicationName != appName {
				continue
			}
			if len(labels) > 0 && !labels[v.VersionLabel] {
				continue
			}
			b.WriteString("<member>" + renderVersionXML(v) + "</member>")
		}
		b.WriteString("</ApplicationVersions>")
		writeXML(w, "DescribeApplicationVersions", b.String())
		return true

	case "DeleteApplicationVersion":
		appName := strings.TrimSpace(vals.Get("ApplicationName"))
		label := strings.TrimSpace(vals.Get("VersionLabel"))
		s.del(ctx, sid, acct, reg, kindVersion, appName+"/"+label)
		writeXML(w, "DeleteApplicationVersion", "")
		return true

	case "ListAvailableSolutionStacks":
		var b strings.Builder
		b.WriteString("<SolutionStacks>")
		for _, st := range defaultSolutionStacks {
			b.WriteString("<member>" + xmlEscape(st) + "</member>")
		}
		b.WriteString("</SolutionStacks><SolutionStackDetails>")
		for _, st := range defaultSolutionStacks {
			b.WriteString("<member><SolutionStackName>" + xmlEscape(st) + "</SolutionStackName><PermittedFileTypes><member>zip</member></PermittedFileTypes></member>")
		}
		b.WriteString("</SolutionStackDetails>")
		writeXML(w, "ListAvailableSolutionStacks", b.String())
		return true

	case "CreateEnvironment":
		appName := strings.TrimSpace(vals.Get("ApplicationName"))
		envName := strings.TrimSpace(vals.Get("EnvironmentName"))
		if appName == "" || envName == "" {
			writeXMLError(w, http.StatusBadRequest, "InvalidParameterValue", "ApplicationName and EnvironmentName are required")
			return true
		}
		var app Application
		if !s.get(ctx, sid, acct, reg, kindApp, appName, &app) {
			app = Application{
				ApplicationArn:  fmt.Sprintf("arn:aws:elasticbeanstalk:%s:%s:application/%s", reg, acct, appName),
				ApplicationName: appName,
				DateCreated:     now,
				DateUpdated:     now,
			}
			_ = s.put(ctx, sid, acct, reg, kindApp, appName, app)
		}
		opts := parseOptionSettings(vals)
		stack := strings.TrimSpace(vals.Get("SolutionStackName"))
		if stack == "" {
			stack = defaultSolutionStacks[4]
		}
		verLabel := strings.TrimSpace(vals.Get("VersionLabel"))
		if verLabel == "" {
			verLabel = "v1"
		}
		tier := strings.TrimSpace(vals.Get("Tier.Name"))
		if tier == "" {
			tier = "WebServer"
		}
		envID := "e-" + randID(5)
		cname := strings.ToLower(envName) + ".eb.ingress.localhost"
		env := Environment{
			EnvironmentName:   envName,
			EnvironmentId:     envID,
			EnvironmentArn:    fmt.Sprintf("arn:aws:elasticbeanstalk:%s:%s:environment/%s/%s", reg, acct, appName, envName),
			ApplicationName:   appName,
			VersionLabel:      verLabel,
			SolutionStackName: stack,
			Description:       vals.Get("Description"),
			Status:            "Ready",
			Health:            "Green",
			HealthStatus:      "Ok",
			CNAME:             cname,
			EndpointURL:       "http://" + cname + ":8080",
			TierName:          tier,
			DateCreated:       now,
			DateUpdated:       now,
			OptionSettings:    opts,
			Image:             resolveContainerImage(stack, opts),
			SessionID:         sid,
			AccountID:         acct,
			Region:            reg,
		}
		s.recordEvent(ctx, sid, acct, reg, appName, envName, verLabel, "INFO", "createEnvironment is starting.")
		if err := s.startEnvContainer(ctx, &env); err != nil {
			env.Status = "Ready"
			env.Health = "Yellow"
			env.HealthStatus = "Degraded"
			s.recordEvent(ctx, sid, acct, reg, appName, envName, verLabel, "WARN", "Container start failed: "+err.Error())
		} else if env.ContainerID != "" {
			s.recordEvent(ctx, sid, acct, reg, appName, envName, verLabel, "INFO", fmt.Sprintf("Environment container %s running on 127.0.0.1:%d (%s)", env.ContainerID[:min(12, len(env.ContainerID))], env.HostPort, env.Image))
		}
		_ = s.put(ctx, sid, acct, reg, kindEnv, envID, env)
		s.recordEvent(ctx, sid, acct, reg, appName, envName, verLabel, "INFO", "Successfully launched environment: "+envName)
		writeXML(w, "CreateEnvironment", renderEnvXML(env))
		return true

	case "DescribeEnvironments":
		appName := strings.TrimSpace(vals.Get("ApplicationName"))
		envNames := toSet(parseMemberList(vals, "EnvironmentNames"))
		envIDs := toSet(parseMemberList(vals, "EnvironmentIds"))
		includeDeleted := strings.EqualFold(vals.Get("IncludeDeleted"), "true")
		envs := listTyped[Environment](ctx, s, sid, acct, reg, kindEnv)
		var b strings.Builder
		b.WriteString("<Environments>")
		for _, env := range envs {
			if !includeDeleted && env.Status == "Terminated" {
				continue
			}
			if appName != "" && env.ApplicationName != appName {
				continue
			}
			if len(envNames) > 0 && !envNames[env.EnvironmentName] {
				continue
			}
			if len(envIDs) > 0 && !envIDs[env.EnvironmentId] {
				continue
			}
			b.WriteString("<member>" + renderEnvXML(env) + "</member>")
		}
		b.WriteString("</Environments>")
		writeXML(w, "DescribeEnvironments", b.String())
		return true

	case "UpdateEnvironment":
		env := s.findEnv(ctx, sid, acct, reg, vals.Get("EnvironmentId"), vals.Get("EnvironmentName"))
		if env == nil {
			writeXMLError(w, http.StatusBadRequest, "InvalidParameterValue", "Environment not found")
			return true
		}
		if v := strings.TrimSpace(vals.Get("VersionLabel")); v != "" {
			env.VersionLabel = v
		}
		if d := vals.Get("Description"); d != "" {
			env.Description = d
		}
		if opts := parseOptionSettings(vals); len(opts) > 0 {
			env.OptionSettings = opts
			newImg := resolveContainerImage(env.SolutionStackName, opts)
			if newImg != env.Image {
				env.Image = newImg
				s.stopEnvContainer(ctx, env)
				_ = s.startEnvContainer(ctx, env)
			}
		}
		env.DateUpdated = now
		env.Status = "Ready"
		_ = s.put(ctx, sid, acct, reg, kindEnv, env.EnvironmentId, *env)
		s.recordEvent(ctx, sid, acct, reg, env.ApplicationName, env.EnvironmentName, env.VersionLabel, "INFO", "Environment update completed successfully.")
		writeXML(w, "UpdateEnvironment", renderEnvXML(*env))
		return true

	case "RestartAppServer":
		env := s.findEnv(ctx, sid, acct, reg, vals.Get("EnvironmentId"), vals.Get("EnvironmentName"))
		if env == nil {
			writeXMLError(w, http.StatusBadRequest, "InvalidParameterValue", "Environment not found")
			return true
		}
		if s.docker != nil && env.ContainerID != "" {
			if err := s.docker.RestartContainer(ctx, env.ContainerID); err != nil {
				s.recordEvent(ctx, sid, acct, reg, env.ApplicationName, env.EnvironmentName, env.VersionLabel, "WARN", "restartAppServer error: "+err.Error())
			}
		}
		env.DateUpdated = now
		_ = s.put(ctx, sid, acct, reg, kindEnv, env.EnvironmentId, *env)
		s.recordEvent(ctx, sid, acct, reg, env.ApplicationName, env.EnvironmentName, env.VersionLabel, "INFO", "restartAppServer completed successfully.")
		writeXML(w, "RestartAppServer", "")
		return true

	case "SwapEnvironmentCNAMEs":
		src := s.findEnv(ctx, sid, acct, reg, vals.Get("SourceEnvironmentId"), vals.Get("SourceEnvironmentName"))
		dst := s.findEnv(ctx, sid, acct, reg, vals.Get("DestinationEnvironmentId"), vals.Get("DestinationEnvironmentName"))
		if src == nil || dst == nil {
			writeXMLError(w, http.StatusBadRequest, "InvalidParameterValue", "Source and destination environments are required")
			return true
		}
		src.CNAME, dst.CNAME = dst.CNAME, src.CNAME
		src.EndpointURL, dst.EndpointURL = dst.EndpointURL, src.EndpointURL
		src.DateUpdated = now
		dst.DateUpdated = now
		_ = s.put(ctx, sid, acct, reg, kindEnv, src.EnvironmentId, *src)
		_ = s.put(ctx, sid, acct, reg, kindEnv, dst.EnvironmentId, *dst)
		s.recordEvent(ctx, sid, acct, reg, src.ApplicationName, src.EnvironmentName, src.VersionLabel, "INFO", "Swapped environment CNAME with "+dst.EnvironmentName)
		s.recordEvent(ctx, sid, acct, reg, dst.ApplicationName, dst.EnvironmentName, dst.VersionLabel, "INFO", "Swapped environment CNAME with "+src.EnvironmentName)
		writeXML(w, "SwapEnvironmentCNAMEs", "")
		return true

	case "TerminateEnvironment":
		env := s.findEnv(ctx, sid, acct, reg, vals.Get("EnvironmentId"), vals.Get("EnvironmentName"))
		if env == nil {
			writeXMLError(w, http.StatusBadRequest, "InvalidParameterValue", "Environment not found")
			return true
		}
		s.stopEnvContainer(ctx, env)
		env.Status = "Terminated"
		env.Health = "Grey"
		env.HealthStatus = "Unknown"
		env.DateUpdated = now
		_ = s.put(ctx, sid, acct, reg, kindEnv, env.EnvironmentId, *env)
		s.recordEvent(ctx, sid, acct, reg, env.ApplicationName, env.EnvironmentName, env.VersionLabel, "INFO", "terminateEnvironment completed successfully.")
		writeXML(w, "TerminateEnvironment", renderEnvXML(*env))
		return true

	case "DescribeEvents":
		appName := strings.TrimSpace(vals.Get("ApplicationName"))
		envName := strings.TrimSpace(vals.Get("EnvironmentName"))
		evs := listTyped[Event](ctx, s, sid, acct, reg, kindEvent)
		sort.Slice(evs, func(i, j int) bool { return evs[i].EventDate > evs[j].EventDate })
		var b strings.Builder
		b.WriteString("<Events>")
		count := 0
		for _, ev := range evs {
			if appName != "" && ev.ApplicationName != appName {
				continue
			}
			if envName != "" && ev.EnvironmentName != envName {
				continue
			}
			b.WriteString("<member>" +
				"<EventDate>" + xmlEscape(ev.EventDate) + "</EventDate>" +
				"<Message>" + xmlEscape(ev.Message) + "</Message>" +
				"<ApplicationName>" + xmlEscape(ev.ApplicationName) + "</ApplicationName>" +
				"<EnvironmentName>" + xmlEscape(ev.EnvironmentName) + "</EnvironmentName>" +
				"<VersionLabel>" + xmlEscape(ev.VersionLabel) + "</VersionLabel>" +
				"<Severity>" + xmlEscape(ev.Severity) + "</Severity>" +
				"</member>")
			count++
			if count >= 100 {
				break
			}
		}
		b.WriteString("</Events>")
		writeXML(w, "DescribeEvents", b.String())
		return true
	}
	return false
}

func (s *Service) findEnv(ctx context.Context, sid, acct, reg, envID, envName string) *Environment {
	if envID != "" {
		var env Environment
		if s.get(ctx, sid, acct, reg, kindEnv, envID, &env) {
			return &env
		}
	}
	if envName != "" {
		envs := listTyped[Environment](ctx, s, sid, acct, reg, kindEnv)
		for _, env := range envs {
			if env.EnvironmentName == envName && env.Status != "Terminated" {
				cp := env
				return &cp
			}
		}
	}
	return nil
}

func renderAppXML(a Application) string {
	return "<ApplicationArn>" + xmlEscape(a.ApplicationArn) + "</ApplicationArn>" +
		"<ApplicationName>" + xmlEscape(a.ApplicationName) + "</ApplicationName>" +
		"<Description>" + xmlEscape(a.Description) + "</Description>" +
		"<DateCreated>" + xmlEscape(a.DateCreated) + "</DateCreated>" +
		"<DateUpdated>" + xmlEscape(a.DateUpdated) + "</DateUpdated>"
}

func renderVersionXML(v ApplicationVersion) string {
	return "<ApplicationVersionArn>" + xmlEscape(v.ApplicationVersionArn) + "</ApplicationVersionArn>" +
		"<ApplicationName>" + xmlEscape(v.ApplicationName) + "</ApplicationName>" +
		"<VersionLabel>" + xmlEscape(v.VersionLabel) + "</VersionLabel>" +
		"<Description>" + xmlEscape(v.Description) + "</Description>" +
		"<Status>" + xmlEscape(v.Status) + "</Status>" +
		"<DateCreated>" + xmlEscape(v.DateCreated) + "</DateCreated>" +
		"<DateUpdated>" + xmlEscape(v.DateUpdated) + "</DateUpdated>"
}

func renderEnvXML(e Environment) string {
	return "<EnvironmentName>" + xmlEscape(e.EnvironmentName) + "</EnvironmentName>" +
		"<EnvironmentId>" + xmlEscape(e.EnvironmentId) + "</EnvironmentId>" +
		"<EnvironmentArn>" + xmlEscape(e.EnvironmentArn) + "</EnvironmentArn>" +
		"<ApplicationName>" + xmlEscape(e.ApplicationName) + "</ApplicationName>" +
		"<VersionLabel>" + xmlEscape(e.VersionLabel) + "</VersionLabel>" +
		"<SolutionStackName>" + xmlEscape(e.SolutionStackName) + "</SolutionStackName>" +
		"<Description>" + xmlEscape(e.Description) + "</Description>" +
		"<EndpointURL>" + xmlEscape(e.EndpointURL) + "</EndpointURL>" +
		"<CNAME>" + xmlEscape(e.CNAME) + "</CNAME>" +
		"<Status>" + xmlEscape(e.Status) + "</Status>" +
		"<Health>" + xmlEscape(e.Health) + "</Health>" +
		"<HealthStatus>" + xmlEscape(e.HealthStatus) + "</HealthStatus>" +
		"<Tier><Name>" + xmlEscape(e.TierName) + "</Name><Type>Standard</Type></Tier>" +
		"<DateCreated>" + xmlEscape(e.DateCreated) + "</DateCreated>" +
		"<DateUpdated>" + xmlEscape(e.DateUpdated) + "</DateUpdated>"
}

func writeXML(w http.ResponseWriter, op, inner string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<%sResponse xmlns="%s"><%sResult>%s</%sResult><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></%sResponse>`,
		op, ebXMLNS, op, inner, op, randID(8), op)
}

func writeXMLError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<ErrorResponse xmlns="%s"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>%s</RequestId></ErrorResponse>`,
		ebXMLNS, xmlEscape(code), xmlEscape(msg), randID(8))
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func toSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, s := range items {
		m[s] = true
	}
	return m
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
