// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// apiError is an answer of the API that is not a success.
type apiError struct {
	status    int
	message   string
	conflicts []string // tasks that are in the way of a new date
}

func (e *apiError) Error() string {
	switch {
	case e.status == http.StatusUnauthorized:
		return "not signed in, or the sign-in has expired. Run `login`."
	case len(e.conflicts) > 0:
		return "the dates do not fit with other tasks:\n  - " + strings.Join(e.conflicts, "\n  - ")
	case e.message != "":
		return e.message
	}
	return fmt.Sprintf("the server answered with status %d", e.status)
}

func isStatus(err error, status int) bool {
	var answer *apiError
	return errors.As(err, &answer) && answer.status == status
}

func readAPIError(status int, body []byte) error {
	var answer struct {
		Error     string `json:"error"`
		Conflicts []struct {
			Message string `json:"message"`
		} `json:"conflicts"`
	}
	_ = json.Unmarshal(body, &answer) // a proxy may answer with a page instead
	result := &apiError{status: status, message: answer.Error}
	for _, conflict := range answer.Conflicts {
		result.conflicts = append(result.conflicts, conflict.Message)
	}
	return result
}

// controlCodes finds control characters in JSON, written out or escaped. An escaped backslash is
// matched as well, so that the text after it is not taken for an escape sequence.
var controlCodes = regexp.MustCompile(`\\\\|\\u00(?:0[0-8b-fB-F]|1[0-9a-fA-F]|7[fF]|[89][0-9a-fA-F])|\\[bfr]|[\x7f-\x{9f}\x{202a}-\x{202e}\x{2066}-\x{2069}]`)

// removeControlCodes keeps titles and notes, which others may have written, from steering the
// terminal: escape sequences and marks for the
// writing direction could hide text, or fake what a command has done.
func removeControlCodes(data []byte) []byte {
	return controlCodes.ReplaceAllFunc(data, func(match []byte) []byte {
		if string(match) == `\\` {
			return match
		}
		return nil
	})
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

func makeRequest(cfg Config, method, path string, body any) ([]byte, error) {
	var content io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		content = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, strings.TrimRight(cfg.BaseURL, "/")+path, content)
	if err != nil {
		return nil, err
	}
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	data = removeControlCodes(data)
	if resp.StatusCode >= 400 {
		return nil, readAPIError(resp.StatusCode, data)
	}
	return data, nil
}

// fetch loads a path into a value of the wanted type.
func fetch[T any](cfg Config, path string) (T, error) {
	var value T
	data, err := makeRequest(cfg, http.MethodGet, path, nil)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return value, fmt.Errorf("the server's answer could not be read: %w", err)
	}
	return value, nil
}

// ─── WORKSPACES ─────────────────────────────────────────────────────────────

type SpaceInfo struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Description     string         `json:"description"`
	TenantID        string         `json:"tenant_id"`
	TenantName      string         `json:"tenant_name"`
	EnableLeveling  bool           `json:"enable_leveling"`
	ExceptionLimits map[string]int `json:"exception_limits"`
}

func fetchAllSpaces(cfg Config) ([]SpaceInfo, error) {
	return fetch[[]SpaceInfo](cfg, "/api/user/spaces")
}

// ─── TASKS ──────────────────────────────────────────────────────────────────

// listChanges is a list of the API, or with Partial only what changed since a version of it.
type listChanges struct {
	Data    []Task      `json:"data"`
	Partial bool        `json:"partial"`
	Removed []string    `json:"removed"`
	Moved   [][2]string `json:"moved"` // new or moved rows: id and the id before it, "" at the top
	Version string      `json:"version"`
}

func (c listChanges) applyTo(tasks []Task) []Task {
	if !c.Partial {
		return c.Data
	}
	byID := indexTasks(tasks)
	for _, task := range c.Data {
		byID[task.ID] = task
	}
	taken := map[string]bool{}
	for _, id := range c.Removed {
		taken[id] = true
	}
	following := map[string]string{}
	for _, move := range c.Moved {
		taken[move[0]] = true
		following[move[1]] = move[0]
	}
	var merged []Task
	addFollowing := func(id string) {
		for next, ok := following[id]; ok; next, ok = following[next] {
			merged = append(merged, byID[next])
		}
	}
	addFollowing("")
	for _, task := range tasks {
		if !taken[task.ID] {
			merged = append(merged, byID[task.ID])
			addFollowing(task.ID)
		}
	}
	return merged
}

// shellTasks keeps the last list in the interactive shell, where each command and each Tab after
// an @ needs it again. The API then only sends what changed. It stays nil for a single command.
var shellTasks *taskList

type taskList struct {
	path, version string
	tasks         []Task
}

func fetchSpaceTasks(cfg Config, space *SpaceInfo) ([]Task, error) {
	query := url.Values{"space_id": {space.ID}, "tenant_id": {space.TenantID}}
	path := "/api/containers?" + query.Encode()
	if shellTasks == nil {
		answer, err := fetch[listChanges](cfg, path)
		return withEffectiveDates(answer.Data, space.EnableLeveling), err
	}

	if shellTasks.path != path {
		*shellTasks = taskList{path: path}
	}
	answer, err := fetch[listChanges](cfg, path+"&since="+url.QueryEscape(shellTasks.version))
	if err != nil {
		return nil, err
	}
	shellTasks.tasks, shellTasks.version = answer.applyTo(shellTasks.tasks), answer.Version
	return withEffectiveDates(slices.Clone(shellTasks.tasks), space.EnableLeveling), nil
}

// activeSpace returns the workspace the person is in, or says that there is none.
func activeSpace(pctx *PathContext) (*SpaceInfo, bool) {
	if pctx.ActiveSpace == nil {
		fail("No workspace selected. Use `ls` to list them and `cd @workspace` to enter one.")
		return nil, false
	}
	return pctx.ActiveSpace, true
}

// activeTasks loads the tasks of the workspace the person is in, or says what went wrong.
func activeTasks(cfg Config, pctx *PathContext) ([]Task, bool) {
	space, ok := activeSpace(pctx)
	if !ok {
		return nil, false
	}
	tasks, err := fetchSpaceTasks(cfg, space)
	if err != nil {
		fail("Loading the tasks: %v", err)
		return nil, false
	}
	return tasks, true
}

// activeTask loads the tasks and the one that is meant by a reference.
func activeTask(cfg Config, pctx *PathContext, ref string) (Task, []Task, bool) {
	tasks, ok := activeTasks(cfg, pctx)
	if !ok {
		return Task{}, nil, false
	}
	task, err := findTask(ref, tasks)
	if err != nil {
		fail("%v", err)
		return Task{}, nil, false
	}
	return task, tasks, true
}

func updateTask(cfg Config, id string, changes map[string]any) error {
	_, err := makeRequest(cfg, http.MethodPut, "/api/containers/"+url.PathEscape(id), changes)
	return err
}

// memberNames maps the ids of the organization's members to names. Without them ids are shown.
func memberNames(cfg Config, tenantID string) map[string]string {
	type member struct {
		ID        string `json:"id"`
		Email     string `json:"email"`
		FirstName string `json:"first_name"`
		LastName  string `json:"last_name"`
	}
	answer, _ := fetch[struct {
		Members []member `json:"members"`
	}](cfg, "/api/tenants/"+url.PathEscape(tenantID)+"/members")
	names := map[string]string{}
	for _, m := range answer.Members {
		names[m.ID] = firstNonEmpty(strings.TrimSpace(m.FirstName+" "+m.LastName), m.Email, m.ID)
	}
	return names
}
