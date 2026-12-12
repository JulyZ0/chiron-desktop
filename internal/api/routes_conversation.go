package api

import (
	"net/http"
)

func registerConversationRoutes(
	mux *http.ServeMux,
	conversationHandler *ConversationHandler,
	shareHandler *ShareHandler,
	planHandler *PlanHandler,
	authMW, rlMW routeMiddleware,
) {
	mux.Handle("GET /v1/conversations", authMW(rlMW(http.HandlerFunc(conversationHandler.List))))
	mux.Handle("POST /v1/conversations", authMW(rlMW(http.HandlerFunc(conversationHandler.Create))))
	mux.Handle("GET /v1/conversations/{id}", authMW(rlMW(http.HandlerFunc(conversationHandler.Get))))
	mux.Handle("GET /v1/conversations/{id}/fork-points", authMW(rlMW(http.HandlerFunc(conversationHandler.ForkPoints))))
	mux.Handle("POST /v1/conversations/{id}/rewind", authMW(rlMW(http.HandlerFunc(conversationHandler.Rewind))))
	mux.Handle("PUT /v1/conversations/{id}", authMW(rlMW(http.HandlerFunc(conversationHandler.Update))))
	mux.Handle("DELETE /v1/conversations/{id}", authMW(rlMW(http.HandlerFunc(conversationHandler.Delete))))

	personaHandler := NewPersonaHandler()
	mux.Handle("GET /v1/personas", authMW(rlMW(http.HandlerFunc(personaHandler.ListForUser))))

	mux.Handle("GET /v1/chat/sessions/{id}/tool-calls/{tcID}/output",
		authMW(rlMW(http.HandlerFunc(conversationHandler.ToolOutput))))

	if planHandler != nil {
		mux.Handle("GET /v1/conversations/{id}/plan", authMW(rlMW(http.HandlerFunc(planHandler.GetPlan))))
		mux.Handle("POST /v1/conversations/{id}/plan", authMW(rlMW(http.HandlerFunc(planHandler.RevisePlan))))
		mux.Handle("POST /v1/conversations/{id}/plan/{plan_id}/decide", authMW(rlMW(http.HandlerFunc(planHandler.DecidePlan))))
		mux.Handle("GET /v1/conversations/{id}/plan/epoch", authMW(rlMW(http.HandlerFunc(planHandler.PlanApprovalEpoch))))
	}

	mux.Handle("POST /v1/conversations/{id}/share", authMW(rlMW(http.HandlerFunc(shareHandler.Create))))
	mux.Handle("GET /v1/conversations/{id}/share", authMW(rlMW(http.HandlerFunc(shareHandler.GetActive))))
	mux.Handle("DELETE /v1/conversations/{id}/share", authMW(rlMW(http.HandlerFunc(shareHandler.Revoke))))

	smHandler := NewSessionMapHandler(conversationHandler.upstreamClient)
	mux.Handle("GET /v1/session-map/workspaces", authMW(rlMW(http.HandlerFunc(smHandler.ListWorkspaces))))
	mux.Handle("POST /v1/session-map/workspaces", authMW(rlMW(http.HandlerFunc(smHandler.CreateWorkspace))))
	mux.Handle("GET /v1/session-map/workspaces/{id}", authMW(rlMW(http.HandlerFunc(smHandler.GetWorkspace))))
	mux.Handle("PUT /v1/session-map/workspaces/{id}", authMW(rlMW(http.HandlerFunc(smHandler.SaveWorkspace))))
	mux.Handle("DELETE /v1/session-map/workspaces/{id}", authMW(rlMW(http.HandlerFunc(smHandler.DeleteWorkspace))))
	mux.Handle("POST /v1/session-map/workspaces/{id}/fork-node", authMW(rlMW(http.HandlerFunc(smHandler.ForkNode))))
	mux.Handle("GET /v1/session-map/projects", authMW(rlMW(http.HandlerFunc(smHandler.ListProjects))))
	mux.Handle("POST /v1/session-map/projects", authMW(rlMW(http.HandlerFunc(smHandler.CreateProject))))
	mux.Handle("PATCH /v1/session-map/projects/{id}", authMW(rlMW(http.HandlerFunc(smHandler.PatchProject))))
	mux.Handle("GET /v1/session-map/projects/{id}/device-write", authMW(rlMW(http.HandlerFunc(smHandler.GetDeviceWriteLease))))
	mux.Handle("POST /v1/session-map/projects/{id}/device-write", authMW(rlMW(http.HandlerFunc(smHandler.SetDeviceWriteLease))))
	mux.Handle("DELETE /v1/session-map/projects/{id}", authMW(rlMW(http.HandlerFunc(smHandler.DeleteWorkspace))))
	mux.Handle("GET /v1/session-map/projects/{id}/sessions", authMW(rlMW(http.HandlerFunc(smHandler.ListProjectSessions))))
	mux.Handle("PUT /v1/session-map/projects/{id}/sessions/{sid}", authMW(rlMW(http.HandlerFunc(smHandler.BindProjectSession))))
	mux.Handle("DELETE /v1/session-map/projects/{id}/sessions/{sid}", authMW(rlMW(http.HandlerFunc(smHandler.UnbindProjectSession))))
	mux.Handle("GET /v1/session-map/projects/{id}/files", authMW(rlMW(http.HandlerFunc(smHandler.ListProjectFiles))))
	mux.Handle("GET /v1/session-map/projects/{id}/files/search", authMW(rlMW(http.HandlerFunc(smHandler.SearchProjectFiles))))
	mux.Handle("GET /v1/session-map/projects/{id}/file", authMW(rlMW(http.HandlerFunc(smHandler.ReadProjectFile))))
	mux.Handle("GET /v1/session-map/projects/{id}/files/search-content", authMW(rlMW(http.HandlerFunc(smHandler.SearchProjectContent))))
	mux.Handle("GET /v1/session-map/projects/{id}/file/raw", authMW(rlMW(http.HandlerFunc(smHandler.RawProjectFile))))
	mux.Handle("GET /v1/session-map/projects/{id}/changes", authMW(rlMW(http.HandlerFunc(smHandler.ListProjectChanges))))
	mux.Handle("POST /v1/session-map/projects/{id}/git/stage", authMW(rlMW(http.HandlerFunc(smHandler.StageProjectGit))))
	mux.Handle("POST /v1/session-map/projects/{id}/git/unstage", authMW(rlMW(http.HandlerFunc(smHandler.UnstageProjectGit))))
	mux.Handle("POST /v1/session-map/projects/{id}/git/commit", authMW(rlMW(http.HandlerFunc(smHandler.CommitProjectGit))))
	mux.Handle("POST /v1/session-map/projects/{id}/git/commit-message", authMW(rlMW(http.HandlerFunc(smHandler.GenerateCommitMessage))))
	mux.Handle("POST /v1/session-map/projects/{id}/git/discard", authMW(rlMW(http.HandlerFunc(smHandler.DiscardProjectGit))))
	mux.Handle("GET /v1/session-map/projects/{id}/git/branches", authMW(rlMW(http.HandlerFunc(smHandler.ListProjectGitBranches))))
	mux.Handle("POST /v1/session-map/projects/{id}/git/branch", authMW(rlMW(http.HandlerFunc(smHandler.BranchProjectGit))))
	mux.Handle("GET /v1/session-map/projects/{id}/diff", authMW(rlMW(http.HandlerFunc(smHandler.ListProjectDiff))))
	mux.Handle("GET /v1/session-map/projects/{id}/git-log", authMW(rlMW(http.HandlerFunc(smHandler.ListProjectLog))))
	mux.Handle("GET /v1/session-map/projects/{id}/commit", authMW(rlMW(http.HandlerFunc(smHandler.ShowProjectCommit))))
	mux.Handle("GET /v1/session-map/projects/{id}/checkpoints", authMW(rlMW(http.HandlerFunc(smHandler.ListProjectCheckpoints))))
	mux.Handle("GET /v1/session-map/projects/{id}/timeline", authMW(rlMW(http.HandlerFunc(smHandler.ProjectTimelineHandler))))
	mux.Handle("GET /v1/session-map/projects/{id}/checkpoint-health", authMW(rlMW(http.HandlerFunc(smHandler.CheckpointHealthHandler))))
	mux.Handle("GET /v1/session-map/projects/{id}/checkpoint-settings", authMW(rlMW(http.HandlerFunc(smHandler.CheckpointSettingsHandler))))
	mux.Handle("PUT /v1/session-map/projects/{id}/checkpoint-settings", authMW(rlMW(http.HandlerFunc(smHandler.CheckpointSettingsPutHandler))))
	mux.Handle("GET /v1/session-map/projects/{id}/vcs", authMW(rlMW(http.HandlerFunc(smHandler.GetProjectVCS))))
	mux.Handle("POST /v1/session-map/projects/{id}/vcs/init", authMW(rlMW(http.HandlerFunc(smHandler.InitProjectVCS))))
	mux.Handle("GET /v1/session-map/unassigned-sessions", authMW(rlMW(http.HandlerFunc(smHandler.ListUnassignedSessions))))
	mux.Handle("GET /v1/session-map/sessions/{sid}/project", authMW(rlMW(http.HandlerFunc(smHandler.SessionProject))))
	mux.Handle("GET /v1/shares", authMW(rlMW(http.HandlerFunc(shareHandler.List))))
}
