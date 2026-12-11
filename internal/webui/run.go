package webui

import (
	"context"
	"net/http"
	"slices"
	"sync"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/tools"
)

type stepState struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type formState struct {
	Step   string           `json:"step"`
	Title  string           `json:"title"`
	Fields []map[string]any `json:"fields"`
}

type downloadState struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

type runState struct {
	ID       string         `json:"id"`
	Source   string         `json:"source"`
	Rule     string         `json:"rule"`
	Function string         `json:"function"`
	Status   string         `json:"status"`
	Message  string         `json:"message"`
	Steps    []stepState    `json:"steps"`
	Form     *formState     `json:"form"`
	Download *downloadState `json:"download"`
}

// 每次运行持有自己的交互和上下文。HTTP 请求结束后仍可轮询进度或提交后续步骤。
type execution struct {
	mu       sync.Mutex
	uiLocale string
	state    runState
	cancel   context.CancelFunc
	done     chan struct{}
	fields   []engine.Field
	answers  chan map[string]any
	log      *logging.Logger
}

func (e *execution) snapshot() runState {
	e.mu.Lock()
	defer e.mu.Unlock()
	state := e.state
	state.Steps = slices.Clone(state.Steps)
	return state
}

func (e *execution) Progress(id, title, status string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.log.Logf(logging.Debug, logging.StepProgress, id, status)
	e.state.Download = nil
	step := stepState{ID: id, Title: title, Status: status}
	for i := range e.state.Steps {
		if e.state.Steps[i].ID == id {
			e.state.Steps[i] = step
			return
		}
	}
	e.state.Steps = append(e.state.Steps, step)
}

func (e *execution) Form(ctx context.Context, step, title string, fields []engine.Field) (map[string]any, error) {
	form := &formState{Step: step, Title: title, Fields: make([]map[string]any, 0, len(fields))}
	for _, f := range fields {
		options := make([]map[string]any, 0, len(f.Options))
		for i, opt := range f.Options {
			options = append(options, map[string]any{"label": opt.Label, "value": i})
		}
		value := f.Value
		switch f.Kind {
		case "select":
			value = nil
			if i := f.ChoiceIndex(f.Value); f.Value != nil && i >= 0 {
				value = i
			}
		case "multiSelect":
			selected := []int{}
			// 表单默认值可以来自工具返回的有类型切片，先按引擎的规则展开。
			for _, item := range f.ChoiceValues() {
				if i := f.ChoiceIndex(item); i >= 0 {
					selected = append(selected, i)
				}
			}
			value = selected
		}
		form.Fields = append(form.Fields, map[string]any{"key": f.Key, "title": f.Title, "kind": f.Kind, "mode": f.Mode, "value": value,
			"required": f.Required, "multiple": f.Multiple, "extensions": f.Extensions, "options": options})
	}
	replies := make(chan map[string]any, 1)
	e.mu.Lock()
	e.state.Form, e.state.Status = form, "waiting"
	e.fields, e.answers = fields, replies
	e.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case values := <-replies:
		return values, nil
	}
}

func (e *execution) execute(ctx context.Context, f engine.Function, lang, uiLocale string) {
	defer close(e.done)
	defer e.cancel()
	native := tools.New()
	native.OnDiagnostic = func(level logging.Level, message string) { e.log.Logf(level, "%s", message) }
	native.OnDownloadProgress = func(done, total int64) {
		e.mu.Lock()
		e.state.Download = &downloadState{Done: done, Total: total}
		e.mu.Unlock()
	}
	e.log.Logf(logging.Info, logging.FunctionStarted, f.ID)
	result := engine.RunLocalized(ctx, f, lang, uiLocale, e, native)
	for _, message := range result.Diagnostics {
		e.log.Logf(logging.Error, "%s", message)
	}
	e.log.Logf(logging.Info, logging.FunctionFinished, f.ID, result.Status)
	e.mu.Lock()
	e.state.Status, e.state.Message = result.Status, result.Message
	e.state.Form, e.state.Download, e.fields, e.answers = nil, nil, nil, nil
	e.mu.Unlock()
}

func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	var req struct{ Source, Rule, Function string }
	if !s.decode(w, r, &req) {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.problem(w, http.StatusServiceUnavailable, "web.error.stopping")
		return
	}
	if s.run != nil {
		select {
		case <-s.run.done:
		default:
			s.mu.Unlock()
			s.problem(w, http.StatusConflict, "web.error.busy")
			return
		}
	}
	for _, rule := range s.loaded[req.Source] {
		if rule.ID != req.Rule {
			continue
		}
		for _, f := range rule.Functions {
			if f.ID != req.Function {
				continue
			}
			id, err := randomID()
			if err != nil {
				s.mu.Unlock()
				s.problem(w, http.StatusInternalServerError, "web.error.start")
				return
			}
			ctx, cancel := context.WithCancel(context.Background())
			cfg := s.space.Load().cfg
			e := &execution{uiLocale: cfg.UILocale, state: runState{ID: id, Source: req.Source, Rule: req.Rule, Function: f.ID, Status: "running", Steps: []stepState{}},
				cancel: cancel, done: make(chan struct{}), log: s.log}
			s.run = e
			go e.execute(ctx, f, cfg.Lang, cfg.UILocale)
			s.mu.Unlock()
			reply(w, e.snapshot())
			return
		}
	}
	s.mu.Unlock()
	s.problem(w, http.StatusNotFound, "web.error.unknownFunction")
}

func (s *Server) currentRun() *execution {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.run
}

func (s *Server) getRun(w http.ResponseWriter, _ *http.Request) {
	if e := s.currentRun(); e != nil {
		reply(w, e.snapshot())
		return
	}
	reply(w, runState{Status: "idle", Steps: []stepState{}})
}

// 选项标识只在本次表单内有效。引擎收到原始 YAML 值，浏览器无需往返传输对象。
func restoreChoices(fields []engine.Field, values map[string]any) bool {
	for _, f := range fields {
		value, ok := values[f.Key]
		if !ok || value == nil || (f.Kind != "select" && f.Kind != "multiSelect") {
			continue
		}
		indices := []any{value}
		if f.Kind == "multiSelect" {
			if indices, ok = value.([]any); !ok {
				return false
			}
		}
		resolved := make([]any, 0, len(indices))
		for _, item := range indices {
			i, ok := item.(float64)
			if !ok || i < 0 || i >= float64(len(f.Options)) || float64(int(i)) != i {
				return false
			}
			resolved = append(resolved, f.Options[int(i)].Value)
		}
		if f.Kind == "select" {
			values[f.Key] = resolved[0]
		} else {
			values[f.Key] = resolved
		}
	}
	return true
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID, Step string
		Values   map[string]any
	}
	if !s.decode(w, r, &req) {
		return
	}
	e := s.currentRun()
	if e != nil {
		e.mu.Lock()
		form, fields := e.state.Form, e.fields
		if e.state.ID == req.ID && form != nil && form.Step == req.Step && e.state.Status == "waiting" {
			e.mu.Unlock()
			if !restoreChoices(fields, req.Values) {
				s.problem(w, http.StatusUnprocessableEntity, "web.error.option")
				return
			}
			values, err := engine.SubmitLocalized(fields, req.Values, e.uiLocale)
			if err != nil {
				apiError(w, http.StatusUnprocessableEntity, err.Error())
				return
			}
			e.mu.Lock()
			if e.state.Form == form && e.state.Status == "waiting" {
				e.state.Form, e.state.Status = nil, "running"
				e.answers <- values
				e.fields, e.answers = nil, nil
				e.mu.Unlock()
				reply(w, struct{}{})
				return
			}
		}
		e.mu.Unlock()
	}
	s.problem(w, http.StatusConflict, "web.error.staleForm")
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	var req struct{ ID string }
	if !s.decode(w, r, &req) {
		return
	}
	e := s.currentRun()
	if e != nil {
		e.mu.Lock()
		if e.state.ID == req.ID && (e.state.Status == "running" || e.state.Status == "waiting") {
			e.state.Form, e.state.Status = nil, "running"
			e.cancel()
			e.mu.Unlock()
			reply(w, struct{}{})
			return
		}
		e.mu.Unlock()
	}
	s.problem(w, http.StatusConflict, "web.error.staleRun")
}
