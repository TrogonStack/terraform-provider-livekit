package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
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
	grpcInvalidArgument    = 3
	grpcNotFound           = 5
	grpcAlreadyExists      = 6
	grpcFailedPrecondition = 9
	grpcUnauthenticated    = 16
)

// fakePublicAPI is an in-memory stand-in for the project, API key, and webhook
// endpoints of the LiveKit Cloud Public API. It is deliberately strict: it
// requires the bearer token, rejects unknown JSON fields and query parameters,
// omits default values from its JSON the way proto3 JSON does, and pages its
// project and key lists. Webhook lists are not paged, as in the real API.
type fakePublicAPI struct {
	mu       sync.Mutex
	projects map[string]*oapi.LivekitPublicapiProjectsV1Project
	// keys and webhooks hold each project's keys and webhooks, oldest first.
	keys          map[string][]*oapi.LivekitPublicapiProjectsV1AccessKey
	webhooks      map[string][]*oapi.LivekitPublicapiProjectsV1Webhook
	nextID        int
	nextKeyNumber int
	nextWebhookID int
	pageSize      int
	// omitGeneratedSecret makes GenerateKey answer without a secret.
	omitGeneratedSecret bool
	// requests counts requests by "METHOD /path pattern".
	requests map[string]int
}

func newFakePublicAPI() *fakePublicAPI {
	return &fakePublicAPI{
		projects: map[string]*oapi.LivekitPublicapiProjectsV1Project{},
		keys:     map[string][]*oapi.LivekitPublicapiProjectsV1AccessKey{},
		webhooks: map[string][]*oapi.LivekitPublicapiProjectsV1Webhook{},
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
	mux.HandleFunc("GET /v0/projects/{id}/keys", f.listKeys)
	mux.HandleFunc("POST /v0/projects/{id}/keys", f.generateKey)
	mux.HandleFunc("DELETE /v0/projects/{id}/keys/{apiKey}", f.deleteKey)
	mux.HandleFunc("GET /v0/projects/{id}/webhooks", f.listWebhooks)
	mux.HandleFunc("POST /v0/projects/{id}/webhooks", f.createWebhook)
	mux.HandleFunc("PATCH /v0/projects/{id}/webhooks/{webhookId}", f.updateWebhook)
	mux.HandleFunc("DELETE /v0/projects/{id}/webhooks/{webhookId}", f.deleteWebhook)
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
	delete(f.keys, id)
	delete(f.webhooks, id)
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
	delete(f.keys, id)
	delete(f.webhooks, id)
	writeJSON(w, map[string]any{})
}

// allowQuery rejects query parameters the endpoint does not define.
func allowQuery(w http.ResponseWriter, r *http.Request, allowed ...string) bool {
	for name := range r.URL.Query() {
		if !slices.Contains(allowed, name) {
			writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "unknown query parameter "+name)
			return false
		}
	}
	return true
}

// projectExistsLocked writes a not-found status when the project does not exist.
func (f *fakePublicAPI) projectExistsLocked(w http.ResponseWriter, projectID string) bool {
	if _, ok := f.projects[projectID]; !ok {
		writeStatus(w, http.StatusNotFound, grpcNotFound, "project not found")
		return false
	}
	return true
}

// nonEmptyOrNil returns nil for an empty string, as proto3 JSON leaves it out.
func nonEmptyOrNil(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

func (f *fakePublicAPI) newKeyLocked(projectID, description string, serviceAccount bool, agentID string) (*oapi.LivekitPublicapiProjectsV1AccessKey, string) {
	f.nextKeyNumber++
	key := &oapi.LivekitPublicapiProjectsV1AccessKey{
		ApiKey:      ptrTo(fmt.Sprintf("APItest%04d", f.nextKeyNumber)),
		Description: ptrTo(description),
		AgentId:     ptrTo(agentID),
		CreatedAt:   ptrTo(time.Date(2026, 2, 1, 0, 0, f.nextKeyNumber, 0, time.UTC)),
		UpdatedAt:   ptrTo(time.Date(2026, 2, 1, 0, 0, f.nextKeyNumber, 0, time.UTC)),
		OwnerId:     ptrTo(""),
		OwnerEmail:  ptrTo(""),
	}
	if !serviceAccount && agentID == "" {
		key.OwnerId = ptrTo("usr_test")
		key.OwnerEmail = ptrTo("developer@example.com")
	}
	f.keys[projectID] = append(f.keys[projectID], key)
	return key, fmt.Sprintf("secret%04d", f.nextKeyNumber)
}

// seedKey adds an API key to a project as if it had been generated elsewhere.
func (f *fakePublicAPI) seedKey(projectID, description string, serviceAccount bool) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	key, _ := f.newKeyLocked(projectID, description, serviceAccount, "")
	return *key.ApiKey
}

// seedAgentKey adds the API key LiveKit Cloud creates for a cloud agent.
func (f *fakePublicAPI) seedAgentKey(projectID, agentID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	key, _ := f.newKeyLocked(projectID, "", false, agentID)
	return *key.ApiKey
}

func (f *fakePublicAPI) keyIndexLocked(projectID, apiKey string) int {
	return slices.IndexFunc(f.keys[projectID], func(k *oapi.LivekitPublicapiProjectsV1AccessKey) bool {
		return *k.ApiKey == apiKey
	})
}

func (f *fakePublicAPI) key(projectID, apiKey string) *oapi.LivekitPublicapiProjectsV1AccessKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := f.keyIndexLocked(projectID, apiKey); i >= 0 {
		return f.keys[projectID][i]
	}
	return nil
}

// removeKey revokes a key out of band, as if it had been revoked in the dashboard.
func (f *fakePublicAPI) removeKey(projectID, apiKey string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := f.keyIndexLocked(projectID, apiKey); i >= 0 {
		f.keys[projectID] = slices.Delete(f.keys[projectID], i, i+1)
	}
}

func wireKey(key *oapi.LivekitPublicapiProjectsV1AccessKey) oapi.LivekitPublicapiProjectsV1AccessKey {
	out := *key
	out.Description = nonEmptyOrNil(out.Description)
	out.AgentId = nonEmptyOrNil(out.AgentId)
	out.OwnerId = nonEmptyOrNil(out.OwnerId)
	out.OwnerEmail = nonEmptyOrNil(out.OwnerEmail)
	return out
}

// listKeys leaves agent keys out unless includeAgentKeys is true, and with an
// ownerId lists only the keys that user owns, so service account keys drop out.
func (f *fakePublicAPI) listKeys(w http.ResponseWriter, r *http.Request) {
	if !allowQuery(w, r, "includeAgentKeys", "ownerId", "page.cursor", "page.pageSize") {
		return
	}
	query := r.URL.Query()

	f.mu.Lock()
	defer f.mu.Unlock()
	projectID := r.PathValue("id")
	if !f.projectExistsLocked(w, projectID) {
		return
	}

	includeAgentKeys := query.Get("includeAgentKeys") == "true"
	ownerID := query.Get("ownerId")
	var matching []*oapi.LivekitPublicapiProjectsV1AccessKey
	for _, key := range f.keys[projectID] {
		if deref(key.AgentId) != "" && !includeAgentKeys {
			continue
		}
		if ownerID != "" && deref(key.OwnerId) != ownerID {
			continue
		}
		matching = append(matching, key)
	}

	// The cursor is the API key of the first key on the page.
	start := 0
	if cursor := query.Get("page.cursor"); cursor != "" {
		start = slices.IndexFunc(matching, func(k *oapi.LivekitPublicapiProjectsV1AccessKey) bool { return *k.ApiKey == cursor })
		if start < 0 {
			writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "invalid page cursor")
			return
		}
	}
	end := min(start+f.pageSize, len(matching))

	items := make([]oapi.LivekitPublicapiProjectsV1AccessKey, 0, end-start)
	for _, key := range matching[start:end] {
		items = append(items, wireKey(key))
	}
	pageInfo := oapi.LivekitPublicapiCommonV1PageInfo{}
	if end < len(matching) {
		pageInfo.HasMore = ptrTo(true)
		pageInfo.NextCursor = matching[end].ApiKey
	}
	writeJSON(w, oapi.LivekitPublicapiProjectsV1ListKeysResponse{Items: &items, PageInfo: &pageInfo})
}

func (f *fakePublicAPI) generateKey(w http.ResponseWriter, r *http.Request) {
	var req oapi.ProjectServiceGenerateKeyJSONRequestBody
	if !decodeStrict(w, r, &req) {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	projectID := r.PathValue("id")
	if !f.projectExistsLocked(w, projectID) {
		return
	}
	key, secret := f.newKeyLocked(projectID, deref(req.Description), deref(req.IsServiceAccount), "")
	if f.omitGeneratedSecret {
		writeJSON(w, oapi.LivekitPublicapiProjectsV1GenerateKeyResponse{ApiKey: key.ApiKey})
		return
	}
	writeJSON(w, oapi.LivekitPublicapiProjectsV1GenerateKeyResponse{ApiKey: key.ApiKey, Secret: &secret})
}

func (f *fakePublicAPI) deleteKey(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	projectID := r.PathValue("id")
	if !f.projectExistsLocked(w, projectID) {
		return
	}
	i := f.keyIndexLocked(projectID, r.PathValue("apiKey"))
	if i < 0 {
		writeStatus(w, http.StatusNotFound, grpcNotFound, "api key not found")
		return
	}
	f.keys[projectID] = slices.Delete(f.keys[projectID], i, i+1)
	writeJSON(w, map[string]any{})
}

func (f *fakePublicAPI) webhookIndexLocked(projectID, webhookID string) int {
	return slices.IndexFunc(f.webhooks[projectID], func(h *oapi.LivekitPublicapiProjectsV1Webhook) bool {
		return *h.Id == webhookID
	})
}

func (f *fakePublicAPI) webhook(projectID, webhookID string) *oapi.LivekitPublicapiProjectsV1Webhook {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := f.webhookIndexLocked(projectID, webhookID); i >= 0 {
		return f.webhooks[projectID][i]
	}
	return nil
}

// removeWebhook deletes a webhook out of band, as if it had been deleted in the dashboard.
func (f *fakePublicAPI) removeWebhook(projectID, webhookID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := f.webhookIndexLocked(projectID, webhookID); i >= 0 {
		f.webhooks[projectID] = slices.Delete(f.webhooks[projectID], i, i+1)
	}
}

func copyFilter(filter *oapi.LivekitFilterParams) *oapi.LivekitFilterParams {
	copied := &oapi.LivekitFilterParams{}
	if filter == nil {
		return copied
	}
	if filter.IncludeEvents != nil {
		copied.IncludeEvents = ptrTo(slices.Clone(*filter.IncludeEvents))
	}
	if filter.ExcludeEvents != nil {
		copied.ExcludeEvents = ptrTo(slices.Clone(*filter.ExcludeEvents))
	}
	return copied
}

// wireWebhook leaves out empty lists, and the filter itself once both are empty.
func wireWebhook(webhook *oapi.LivekitPublicapiProjectsV1Webhook) oapi.LivekitPublicapiProjectsV1Webhook {
	out := *webhook
	out.Name = nonEmptyOrNil(out.Name)
	filter := copyFilter(webhook.FilterParams)
	for _, events := range []**[]string{&filter.IncludeEvents, &filter.ExcludeEvents} {
		if *events != nil && len(**events) == 0 {
			*events = nil
		}
	}
	out.FilterParams = filter
	if filter.IncludeEvents == nil && filter.ExcludeEvents == nil {
		out.FilterParams = nil
	}
	return out
}

func validWebhookURL(url string) bool {
	return strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://")
}

func (f *fakePublicAPI) listWebhooks(w http.ResponseWriter, r *http.Request) {
	if !allowQuery(w, r, "page.cursor", "page.pageSize") {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	projectID := r.PathValue("id")
	if !f.projectExistsLocked(w, projectID) {
		return
	}
	items := make([]oapi.LivekitPublicapiProjectsV1Webhook, 0, len(f.webhooks[projectID]))
	for _, webhook := range f.webhooks[projectID] {
		items = append(items, wireWebhook(webhook))
	}
	writeJSON(w, oapi.LivekitPublicapiProjectsV1ListWebhooksResponse{Items: &items, PageInfo: &oapi.LivekitPublicapiCommonV1PageInfo{}})
}

// createWebhook signs with the oldest key of the project when the request names
// none, and saves that key on the webhook.
func (f *fakePublicAPI) createWebhook(w http.ResponseWriter, r *http.Request) {
	var req oapi.ProjectServiceCreateWebhookJSONRequestBody
	if !decodeStrict(w, r, &req) {
		return
	}
	if !validWebhookURL(deref(req.Url)) {
		writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "url must be an http or https URL")
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	projectID := r.PathValue("id")
	if !f.projectExistsLocked(w, projectID) {
		return
	}
	signingKey := deref(req.SigningKey)
	switch {
	case signingKey != "" && f.keyIndexLocked(projectID, signingKey) < 0:
		writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "signing key is not an API key of the project")
		return
	case signingKey == "" && len(f.keys[projectID]) == 0:
		writeStatus(w, http.StatusBadRequest, grpcFailedPrecondition, "project has no API key to sign deliveries")
		return
	case signingKey == "":
		signingKey = *f.keys[projectID][0].ApiKey
	}

	f.nextWebhookID++
	webhook := &oapi.LivekitPublicapiProjectsV1Webhook{
		Id:           ptrTo(fmt.Sprintf("wh_%04d", f.nextWebhookID)),
		Name:         ptrTo(deref(req.Name)),
		Url:          req.Url,
		SigningKey:   &signingKey,
		FilterParams: copyFilter(req.FilterParams),
	}
	f.webhooks[projectID] = append(f.webhooks[projectID], webhook)
	writeJSON(w, oapi.LivekitPublicapiProjectsV1CreateWebhookResponse{Webhook: ptrTo(wireWebhook(webhook))})
}

// updateWebhook changes the fields the request sets. An empty signing key leaves
// it unchanged, and a filter replaces the whole filter.
func (f *fakePublicAPI) updateWebhook(w http.ResponseWriter, r *http.Request) {
	var req oapi.ProjectServiceUpdateWebhookJSONRequestBody
	if !decodeStrict(w, r, &req) {
		return
	}
	if req.Url != nil && !validWebhookURL(*req.Url) {
		writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "url must be an http or https URL")
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	projectID := r.PathValue("id")
	if !f.projectExistsLocked(w, projectID) {
		return
	}
	i := f.webhookIndexLocked(projectID, r.PathValue("webhookId"))
	if i < 0 {
		writeStatus(w, http.StatusNotFound, grpcNotFound, "webhook not found")
		return
	}
	webhook := f.webhooks[projectID][i]
	if signingKey := deref(req.SigningKey); signingKey != "" {
		if f.keyIndexLocked(projectID, signingKey) < 0 {
			writeStatus(w, http.StatusBadRequest, grpcInvalidArgument, "signing key is not an API key of the project")
			return
		}
		webhook.SigningKey = &signingKey
	}
	if req.Name != nil {
		webhook.Name = ptrTo(*req.Name)
	}
	if req.Url != nil {
		webhook.Url = ptrTo(*req.Url)
	}
	if req.FilterParams != nil {
		webhook.FilterParams = copyFilter(req.FilterParams)
	}
	writeJSON(w, oapi.LivekitPublicapiProjectsV1UpdateWebhookResponse{Webhook: ptrTo(wireWebhook(webhook))})
}

func (f *fakePublicAPI) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	projectID := r.PathValue("id")
	if !f.projectExistsLocked(w, projectID) {
		return
	}
	i := f.webhookIndexLocked(projectID, r.PathValue("webhookId"))
	if i < 0 {
		writeStatus(w, http.StatusNotFound, grpcNotFound, "webhook not found")
		return
	}
	f.webhooks[projectID] = slices.Delete(f.webhooks[projectID], i, i+1)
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
