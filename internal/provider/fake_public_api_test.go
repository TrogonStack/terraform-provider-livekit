package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

const testSessionToken = "test-session-token"

// gRPC status codes the fake answers with, in the google.rpc.Status envelope.
const (
	grpcInvalidArgument = 3
	grpcNotFound        = 5
	grpcAlreadyExists   = 6
	grpcUnauthenticated = 16
)

// fakePublicAPI is an in-memory stand-in for the project endpoints of the LiveKit
// Cloud Public API. It is deliberately strict: it requires the bearer token,
// rejects unknown JSON fields, omits default values from its JSON the way proto3
// JSON does, and pages its list responses.
type fakePublicAPI struct {
	mu       sync.Mutex
	projects map[string]*oapi.LivekitPublicapiProjectsV1Project
	nextID   int
	pageSize int
	// requests counts requests by "METHOD /path pattern".
	requests map[string]int
}

func newFakePublicAPI() *fakePublicAPI {
	return &fakePublicAPI{
		projects: map[string]*oapi.LivekitPublicapiProjectsV1Project{},
		pageSize: 2,
		requests: map[string]int{},
	}
}

func (f *fakePublicAPI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v0/projects", f.listProjects)
	mux.HandleFunc("POST /v0/projects", f.createProject)
	mux.HandleFunc("POST /v0/workspaces/{workspaceId}/projects", f.createWorkspaceProject)
	mux.HandleFunc("GET /v0/projects/{id}", f.getProject)
	mux.HandleFunc("PATCH /v0/projects/{id}", f.updateProject)
	mux.HandleFunc("DELETE /v0/projects/{id}", f.deleteProject)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testSessionToken {
			writeStatus(w, http.StatusUnauthorized, grpcUnauthenticated, "missing or invalid session token")
			return
		}
		_, pattern := mux.Handler(r)
		f.mu.Lock()
		f.requests[pattern]++
		f.mu.Unlock()
		mux.ServeHTTP(w, r)
	})
}

// requestCount returns how many requests matched a route pattern, such as "PATCH /v0/projects/{id}".
func (f *fakePublicAPI) requestCount(pattern string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[pattern]
}

// seed adds a project as if it had been created elsewhere, such as the dashboard.
func (f *fakePublicAPI) seed(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.newProjectLocked(oapi.LivekitPublicapiProjectsV1CreateProjectRequest{Name: &name})
	return *p.Id
}

// seedInWorkspace adds a project to an existing workspace, as if it had been created elsewhere.
func (f *fakePublicAPI) seedInWorkspace(name, workspaceID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.newProjectLocked(oapi.LivekitPublicapiProjectsV1CreateProjectRequest{Name: &name, WorkspaceId: &workspaceID})
	return *p.Id
}

// remove deletes a project out of band, as if it had been deleted in the dashboard.
func (f *fakePublicAPI) remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.projects, id)
}

func (f *fakePublicAPI) get(id string) *oapi.LivekitPublicapiProjectsV1Project {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.projects[id]
}

func writeStatus(w http.ResponseWriter, httpStatus, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(httpStatus)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message, "details": []any{}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// decodeStrict decodes a request body, rejecting fields the API schema does not have.
func decodeStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "invalid request body: "+err.Error())
		return false
	}
	return true
}

// wire returns a copy of p shaped like proto3 JSON: false booleans, empty strings,
// and empty lists are left out.
func wire(p *oapi.LivekitPublicapiProjectsV1Project) oapi.LivekitPublicapiProjectsV1Project {
	out := *p
	for _, b := range []**bool{
		&out.IsPrivate, &out.EnableAnalytics, &out.EnableAutoCreate, &out.EnableRemoteUnmute,
		&out.EnableUserDataRecording, &out.EnableUserDataTraining, &out.RequireExplicitDispatch,
		&out.EnableInferenceRegionRestriction, &out.EnablePiiRedaction,
	} {
		if *b != nil && !**b {
			*b = nil
		}
	}
	for _, l := range []**[]string{&out.EnabledCodecs, &out.PinnedRegions} {
		if *l != nil && len(**l) == 0 {
			*l = nil
		}
	}
	return out
}

func ptrTo[T any](v T) *T { return &v }

func (f *fakePublicAPI) subdomainTakenLocked(subdomain, exceptID string) bool {
	for id, p := range f.projects {
		if id != exceptID && deref(p.Subdomain) == subdomain {
			return true
		}
	}
	return false
}

func (f *fakePublicAPI) newProjectLocked(req oapi.LivekitPublicapiProjectsV1CreateProjectRequest) *oapi.LivekitPublicapiProjectsV1Project {
	f.nextID++
	id := fmt.Sprintf("p_%04d", f.nextID)
	subdomain := deref(req.Subdomain)
	if subdomain == "" {
		subdomain = strings.ToLower(strings.ReplaceAll(deref(req.Name), " ", "-")) + "-" + strconv.Itoa(f.nextID)
	}
	workspaceID := deref(req.WorkspaceId)
	if workspaceID == "" {
		workspaceID = fmt.Sprintf("wo_%04d", f.nextID)
	}
	region := deref(req.UserDataRegion)
	if region == "" {
		region = "us"
	}
	orDefault := func(v *bool, def bool) *bool {
		if v == nil {
			return ptrTo(def)
		}
		return ptrTo(*v)
	}
	listOrEmpty := func(v *[]string) *[]string {
		if v == nil {
			return &[]string{}
		}
		return ptrTo(append([]string(nil), *v...))
	}
	p := &oapi.LivekitPublicapiProjectsV1Project{
		Id:                               &id,
		Name:                             req.Name,
		Subdomain:                        &subdomain,
		Url:                              ptrTo("wss://" + subdomain + ".livekit.cloud"),
		WorkspaceId:                      &workspaceID,
		CreatorId:                        ptrTo("usr_test"),
		CreatedAt:                        ptrTo(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		UserDataRegion:                   &region,
		IsPrivate:                        orDefault(req.IsPrivate, false),
		EnableAnalytics:                  orDefault(req.EnableAnalytics, true),
		EnableAutoCreate:                 orDefault(req.EnableAutoCreate, true),
		EnableRemoteUnmute:               orDefault(req.EnableRemoteUnmute, false),
		EnableUserDataRecording:          orDefault(req.EnableUserDataRecording, true),
		EnableUserDataTraining:           orDefault(req.EnableUserDataTraining, false),
		RequireExplicitDispatch:          orDefault(req.RequireExplicitDispatch, false),
		EnableInferenceRegionRestriction: orDefault(req.EnableInferenceRegionRestriction, false),
		EnablePiiRedaction:               orDefault(req.EnablePiiRedaction, false),
		EnabledCodecs:                    listOrEmpty(req.EnabledCodecs),
		PinnedRegions:                    listOrEmpty(req.PinnedRegions),
	}
	f.projects[id] = p
	return p
}

func (f *fakePublicAPI) listProjects(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	ids := make([]string, 0, len(f.projects))
	for id := range f.projects {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	// The cursor is the ID of the first project on the page.
	start := 0
	if cursor := r.URL.Query().Get("page.cursor"); cursor != "" {
		start = sort.SearchStrings(ids, cursor)
		if start == len(ids) || ids[start] != cursor {
			writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "invalid page cursor")
			return
		}
	}
	end := min(start+f.pageSize, len(ids))

	items := make([]oapi.LivekitPublicapiProjectsV1Project, 0, end-start)
	for _, id := range ids[start:end] {
		items = append(items, wire(f.projects[id]))
	}
	pageInfo := oapi.LivekitPublicapiCommonV1PageInfo{}
	if end < len(ids) {
		pageInfo.HasMore = ptrTo(true)
		pageInfo.NextCursor = ptrTo(ids[end])
	}
	writeJSON(w, oapi.LivekitPublicapiProjectsV1ListProjectsResponse{Items: &items, PageInfo: &pageInfo})
}

func (f *fakePublicAPI) createProject(w http.ResponseWriter, r *http.Request) {
	var req oapi.LivekitPublicapiProjectsV1CreateProjectRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	f.create(w, req)
}

// createWorkspaceProject puts the project in the workspace of the path, which
// the body may repeat but not contradict.
func (f *fakePublicAPI) createWorkspaceProject(w http.ResponseWriter, r *http.Request) {
	var req oapi.WorkspaceServiceCreateProjectJSONRequestBody
	if !decodeStrict(w, r, &req) {
		return
	}
	workspaceID := r.PathValue("workspaceId")
	if body := deref(req.WorkspaceId); body != "" && body != workspaceID {
		writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "workspaceId does not match the path")
		return
	}
	req.WorkspaceId = &workspaceID
	f.create(w, req)
}

func (f *fakePublicAPI) create(w http.ResponseWriter, req oapi.LivekitPublicapiProjectsV1CreateProjectRequest) {
	if deref(req.Name) == "" {
		writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "name is required")
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if s := deref(req.Subdomain); s != "" && f.subdomainTakenLocked(s, "") {
		writeStatus(w, http.StatusConflict, grpcAlreadyExists, "subdomain is taken")
		return
	}
	p := f.newProjectLocked(req)
	writeJSON(w, oapi.LivekitPublicapiProjectsV1CreateProjectResponse{Project: ptrTo(wire(p))})
}

func (f *fakePublicAPI) getProject(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.projects[r.PathValue("id")]
	if !ok {
		writeStatus(w, http.StatusNotFound, grpcNotFound, "project not found")
		return
	}
	writeJSON(w, oapi.LivekitPublicapiProjectsV1GetProjectResponse{Project: ptrTo(wire(p))})
}

func (f *fakePublicAPI) updateProject(w http.ResponseWriter, r *http.Request) {
	var req oapi.ProjectServiceUpdateProjectJSONRequestBody
	if !decodeStrict(w, r, &req) {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	id := r.PathValue("id")
	p, ok := f.projects[id]
	if !ok {
		writeStatus(w, http.StatusNotFound, grpcNotFound, "project not found")
		return
	}
	if req.Subdomain != nil && f.subdomainTakenLocked(*req.Subdomain, id) {
		writeStatus(w, http.StatusConflict, grpcAlreadyExists, "subdomain is taken")
		return
	}

	if req.Name != nil {
		p.Name = req.Name
	}
	if req.Subdomain != nil {
		p.Subdomain = req.Subdomain
		p.Url = ptrTo("wss://" + *req.Subdomain + ".livekit.cloud")
	}
	for _, b := range []struct{ from, to **bool }{
		{&req.IsPrivate, &p.IsPrivate},
		{&req.EnableAnalytics, &p.EnableAnalytics},
		{&req.EnableAutoCreate, &p.EnableAutoCreate},
		{&req.EnableRemoteUnmute, &p.EnableRemoteUnmute},
		{&req.EnableUserDataRecording, &p.EnableUserDataRecording},
		{&req.EnableUserDataTraining, &p.EnableUserDataTraining},
		{&req.RequireExplicitDispatch, &p.RequireExplicitDispatch},
		{&req.EnableInferenceRegionRestriction, &p.EnableInferenceRegionRestriction},
		{&req.EnablePiiRedaction, &p.EnablePiiRedaction},
	} {
		if *b.from != nil {
			*b.to = ptrTo(**b.from)
		}
	}
	if req.EnabledCodecs != nil {
		p.EnabledCodecs = ptrTo(append([]string{}, *req.EnabledCodecs...))
	}
	if req.PinnedRegions != nil {
		p.PinnedRegions = ptrTo(append([]string{}, deref(req.PinnedRegions.Regions)...))
	}
	writeJSON(w, oapi.LivekitPublicapiProjectsV1UpdateProjectResponse{Project: ptrTo(wire(p))})
}

func (f *fakePublicAPI) deleteProject(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := r.PathValue("id")
	if _, ok := f.projects[id]; !ok {
		writeStatus(w, http.StatusNotFound, grpcNotFound, "project not found")
		return
	}
	delete(f.projects, id)
	writeJSON(w, map[string]any{})
}

// newPublicTestServer serves a fake Public API without injecting a client, for
// tests that exercise the provider's own configuration.
func newPublicTestServer(t *testing.T) (*fakePublicAPI, *httptest.Server) {
	t.Helper()
	fake := newFakePublicAPI()
	server := httptest.NewServer(fake.handler())
	t.Cleanup(server.Close)
	return fake, server
}

// setupPublicTestServer serves a fake Public API and injects a client for it as
// testAPIClient.public.
func setupPublicTestServer(t *testing.T) (*fakePublicAPI, *httptest.Server) {
	t.Helper()
	fake, server := newPublicTestServer(t)

	client, err := public.New(server.URL, testSessionToken, oapi.WithHTTPClient(server.Client()))
	if err != nil {
		t.Fatalf("failed to create public API client: %v", err)
	}
	injectTestClient(t).public = client
	return fake, server
}
