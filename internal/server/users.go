package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/auth"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// App users log in from the phone talk page (/talk) and chat with their agent
// through a virtual device named "user-<id>". Accounts are managed by the admin.

type userCtxKey struct{}

const minPasswordLen = 6

func (s *Server) requireUser(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		id, ok := s.admin.VerifyUser(token)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		u, err := s.store.GetUser(id)
		if err != nil || !u.Enabled {
			writeErr(w, http.StatusUnauthorized, "账号不存在或已被停用")
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userCtxKey{}, u)))
	})
}

func ctxUser(r *http.Request) *store.User { return r.Context().Value(userCtxKey{}).(*store.User) }

// userDeviceAllowed checks a WebSocket connection that claims a user's virtual device.
// These devices always need a valid device token, even when device auth is off.
func (s *Server) userDeviceAllowed(r *http.Request, deviceID, clientID string) bool {
	id, err := strconv.ParseInt(strings.TrimPrefix(deviceID, store.UserDevicePrefix), 10, 64)
	if err != nil {
		return false
	}
	token := strings.TrimSpace(strings.TrimPrefix(headerOrQuery(r, "Authorization", "authorization", "token"), "Bearer "))
	if !s.device.VerifyDevice(token, clientID, deviceID) {
		return false
	}
	u, err := s.store.GetUser(id)
	return err == nil && u.Enabled
}

type userView struct {
	store.User
	Online bool `json:"online"`
}

func (s *Server) viewUser(u *store.User) userView {
	return userView{User: *u, Online: s.sessions.Online(u.DeviceID())}
}

// ---- user-facing API (/api/user/*) ----

func (s *Server) handleUserLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	u, err := s.store.GetUserByName(strings.TrimSpace(req.Username))
	if err != nil || !auth.CheckPassword(u.PasswordHash, req.Password) {
		time.Sleep(500 * time.Millisecond)
		writeErr(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	if !u.Enabled {
		writeErr(w, http.StatusForbidden, "账号已被停用，请联系管理员")
		return
	}
	s.store.TouchUserLogin(u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"token": s.admin.UserToken(u.ID), "user": s.viewUser(u)})
}

func (s *Server) handleUserMe(w http.ResponseWriter, r *http.Request) {
	u := ctxUser(r)
	agentName := ""
	if u.AgentID != 0 {
		if a, err := s.store.GetAgent(u.AgentID); err == nil {
			agentName = a.Name
		}
	}
	if agentName == "" {
		if a, err := s.store.DefaultAgent(); err == nil {
			agentName = a.Name
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": s.viewUser(u), "agent_name": agentName})
}

func (s *Server) handleUserPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if !decode(w, r, &req) {
		return
	}
	u := ctxUser(r)
	if !auth.CheckPassword(u.PasswordHash, req.OldPassword) {
		time.Sleep(500 * time.Millisecond)
		writeErr(w, http.StatusBadRequest, "原密码错误")
		return
	}
	if utf8.RuneCountInString(req.NewPassword) < minPasswordLen {
		writeErr(w, http.StatusBadRequest, "新密码至少 6 位")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		storeErr(w, err)
		return
	}
	if err := s.store.SetUserPassword(u.ID, hash); err != nil {
		storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleUserVoiceClient issues WebSocket credentials for the user's virtual device.
func (s *Server) handleUserVoiceClient(w http.ResponseWriter, r *http.Request) {
	u := ctxUser(r)
	clientID := uuid.NewString()
	if err := s.store.EnsureUserDevice(u, clientID); err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"device_id": u.DeviceID(), "client_id": clientID,
		"token": s.device.DeviceToken(clientID, u.DeviceID()), "websocket": s.websocketURL(r),
	})
}

func (s *Server) handleUserMessages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	list, err := s.store.ListMessages(ctxUser(r).DeviceID(), before, limit)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleUserClearMessages(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteMessages(ctxUser(r).DeviceID()); err != nil {
		storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- admin user management (/api/users) ----

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListUsers()
	if err != nil {
		storeErr(w, err)
		return
	}
	out := make([]userView, len(list))
	for i := range list {
		out[i] = s.viewUser(&list[i])
	}
	writeJSON(w, http.StatusOK, out)
}

func validUsername(name string) bool {
	if n := utf8.RuneCountInString(name); n < 2 || n > 32 {
		return false
	}
	return !strings.ContainsAny(name, " \t\r\n/\\")
}

func (s *Server) handleSaveUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Nickname string `json:"nickname"`
		AgentID  int64  `json:"agent_id"`
		Enabled  *bool  `json:"enabled"`
	}
	if !decode(w, r, &req) {
		return
	}
	u := store.User{ID: pathID(r), Username: strings.TrimSpace(req.Username), Nickname: strings.TrimSpace(req.Nickname), AgentID: req.AgentID, Enabled: true}
	if req.Enabled != nil {
		u.Enabled = *req.Enabled
	}
	if !validUsername(u.Username) {
		writeErr(w, http.StatusBadRequest, "用户名需 2-32 个字符，且不能包含空格或斜杠")
		return
	}
	if u.ID == 0 || req.Password != "" {
		if utf8.RuneCountInString(req.Password) < minPasswordLen {
			writeErr(w, http.StatusBadRequest, "密码至少 6 位")
			return
		}
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			storeErr(w, err)
			return
		}
		u.PasswordHash = hash
	}
	if u.AgentID != 0 {
		if _, err := s.store.GetAgent(u.AgentID); err != nil {
			writeErr(w, http.StatusBadRequest, "智能体不存在")
			return
		}
	}
	if err := s.store.SaveUser(&u); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			writeErr(w, http.StatusConflict, "用户名已存在")
			return
		}
		storeErr(w, err)
		return
	}
	saved, err := s.store.GetUser(u.ID)
	if err != nil {
		storeErr(w, err)
		return
	}
	if _, err := s.store.GetDevice(saved.DeviceID()); err == nil {
		s.store.EnsureUserDevice(saved, "")
	}
	if !saved.Enabled {
		s.sessions.KickDevice(saved.DeviceID())
	}
	writeJSON(w, http.StatusOK, s.viewUser(saved))
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	if err := s.store.DeleteUser(id); err != nil {
		storeErr(w, err)
		return
	}
	s.sessions.KickDevice(store.UserDevicePrefix + strconv.FormatInt(id, 10))
	w.WriteHeader(http.StatusNoContent)
}
