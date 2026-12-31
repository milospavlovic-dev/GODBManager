package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"godbmanager/internal/history"
)

const historyPage = 300 // entries in one answer

func (s *Server) listHistory(w http.ResponseWriter, r *http.Request) {
	list, more, err := s.cfg.History.Find(ownerFrom(r).ID, r.URL.Query().Get("q"), historyPage)
	if err != nil {
		s.log.Error("read history", "err", err)
		apiError(w, http.StatusInternalServerError, "Cannot read the history.")
		return
	}
	if list == nil {
		list = []history.Entry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": list, "more": more})
}

func (s *Server) historyEntry(w http.ResponseWriter, r *http.Request) {
	e, err := s.cfg.History.Get(ownerFrom(r).ID, r.PathValue("id"))
	if errors.Is(err, history.ErrNotFound) {
		apiError(w, http.StatusNotFound, "This script is no longer in the history.")
		return
	}
	if err != nil {
		s.log.Error("read history", "err", err)
		apiError(w, http.StatusInternalServerError, "Cannot read the history.")
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) clearHistory(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.History.Clear(ownerFrom(r).ID); err != nil {
		s.log.Error("clear history", "err", err)
		apiError(w, http.StatusInternalServerError, "Cannot delete the history.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// keepClosed keeps the text of a tab that was closed without being saved.
func (s *Server) keepClosed(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SQL      string `json:"sql"`
		Profile  string `json:"profile"`
		Server   string `json:"server"`
		Login    string `json:"login"`
		Database string `json:"database"`
	}
	// The script can be larger than what readJSON takes.
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&in); err != nil {
		apiError(w, http.StatusBadRequest, "Malformed request.")
		return
	}
	if strings.TrimSpace(in.SQL) != "" {
		if _, err := s.cfg.History.Add(ownerFrom(r).ID, history.Entry{SQL: in.SQL, Profile: in.Profile, Server: in.Server, Login: in.Login,
			Database: in.Database, Result: history.Result{State: history.Closed}}); err != nil {
			s.log.Error("write history", "err", err)
			apiError(w, http.StatusInternalServerError, "Cannot write the history.")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// record writes a run to the history before it starts, so that it is there
// even if the application stops, and returns what to call at its end. A
// history that cannot be written does not stop the query.
func (q *querySocket) record(t *tab, sql string) func(done doneMsg, rows int64) {
	owner, log := q.sess.Owner.ID, q.srv.cfg.History
	t.mu.Lock()
	db := t.database
	t.mu.Unlock()
	id, err := log.Add(owner, history.Entry{SQL: sql, Profile: t.profile, Server: t.info.ServerName, Login: t.info.Login, Database: db})
	if err != nil {
		q.log.Warn("write history", "err", err)
		return func(doneMsg, int64) {}
	}
	return func(done doneMsg, rows int64) {
		r := history.Result{State: history.OK, Ms: done.ElapsedMs, Rows: rows}
		switch {
		case done.Cancelled:
			r.State = history.Cancelled
		case done.Failure != "":
			r.State = history.Failed
		case done.Errors > 0:
			r.State = history.Errors
		}
		if err := log.End(owner, id, r); err != nil {
			q.log.Warn("write history", "err", err)
		}
	}
}
