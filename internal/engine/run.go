package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"scriptpanel/internal/i18n"
)

type Interaction interface {
	Form(ctx context.Context, step, title string, fields []Field) (map[string]any, error)
	Progress(step, title, status string)
}
type ToolRuntime interface {
	Call(ctx context.Context, name string, params map[string]any) (any, error)
	CleanupSuccess() error
}
type RunResult struct {
	Status, Message string
	Outputs         map[string]any
	Diagnostics     []string
	RollbackErrors  []string
}
type execution struct {
	ui        Interaction
	tools     ToolRuntime
	expr      *Expressions
	locale    string
	uiLocale  string
	templates map[string]*Template
	result    RunResult
	started   []record
	finished  bool
}

// 每次调用都新建作用域。回滚记录持有其引用，模板返回后仍能读取该次调用的数据。
type callFrame struct {
	expressionScope
	body   []Step
	prefix string
}

type record struct {
	frame      *callFrame
	id, status string
	undo       func() error
}

func (e *execution) enabled(s Step, f *callFrame) (bool, error) {
	v, err := e.expr.resolve(s.When, f.expressionScope)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("when must be a boolean")
	}
	return b, nil
}

func (e *execution) execute(ctx context.Context, s Step, title string, f *callFrame) (any, error) {
	if s.Action == "call" {
		t := e.templates[s.Call]
		if t == nil {
			return nil, fmt.Errorf("unknown template %s", s.Call)
		}
		params, err := e.expr.resolveMapping(s.Payload.(map[string]any), f.expressionScope)
		if err != nil {
			return nil, err
		}
		child := &callFrame{
			expressionScope: expressionScope{inputs: params, steps: map[string]any{}},
			body:            t.Steps, prefix: f.prefix + s.ID + ".",
		}
		if err := e.runSteps(ctx, child); err != nil || e.finished {
			return nil, err
		}
		return e.expr.resolveMapping(t.Outputs, child.expressionScope)
	}

	resolve := e.expr.resolve
	if s.Action == "fields" {
		resolve = e.expr.resolveFormFields
	}
	v, err := resolve(s.Payload, f.expressionScope)
	if err != nil {
		return nil, err
	}
	switch s.Action {
	case "use":
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("tool parameters must be a mapping")
		}
		if !IsRollback(ctx) {
			ctx = context.WithValue(ctx, stepRollbackKey{}, &e.started[len(e.started)-1].undo)
		}
		return e.tools.Call(ctx, s.Tool, m)
	case "fields":
		fields, err := PrepareFields(v, e.locale)
		if err != nil {
			return nil, err
		}
		answer, err := e.ui.Form(ctx, f.prefix+s.ID, title, fields)
		if err != nil {
			return nil, err
		}
		return SubmitLocalized(fields, answer, e.uiLocale)
	case "finish":
		if err := validateText(v); err != nil {
			return nil, err
		}
		return Localized(v, e.locale), nil
	case "value":
		return v, nil
	default:
		return nil, fmt.Errorf("unknown step action %s", s.Action)
	}
}

func (e *execution) recordStepError(id string, rollback bool, cause error) {
	r := &e.result
	logFormat := "Step %s: %s"
	if rollback {
		logFormat = "Rollback %s failed: %s"
		r.RollbackErrors = append(r.RollbackErrors, fmt.Sprintf(i18n.Text(e.uiLocale, "run.rollbackError"), id, DiagnosticTextForLocale(cause, e.uiLocale)))
	}
	r.Diagnostics = append(r.Diagnostics, fmt.Sprintf(logFormat, id, DiagnosticLogText(cause)))
}

type rollbackKey struct{}
type stepRollbackKey struct{}

// OnStepRollback 在当前工具步骤登记一次补偿，工作流成功后随运行记录一起释放。
func OnStepRollback(ctx context.Context, undo func() error) {
	if slot, ok := ctx.Value(stepRollbackKey{}).(*func() error); ok {
		*slot = undo
	}
}

// RollbackContext 创建补偿操作的上下文，允许它在正向操作已取消后完成。
func RollbackContext(ctx context.Context) context.Context {
	return context.WithValue(context.WithoutCancel(ctx), rollbackKey{}, true)
}

func IsRollback(ctx context.Context) bool {
	return ctx.Value(rollbackKey{}) == true
}

func (e *execution) rollback(ctx context.Context) {
	// 正向操作已退出，补偿操作必须使用未被取消的上下文。
	ctx = RollbackContext(ctx)
	for i := len(e.started) - 1; i >= 0; i-- {
		target := e.started[i]
		f := target.frame
		for _, s := range f.body {
			if s.RollbackFor != target.id || !slices.Contains(s.RollbackStatuses, target.status) {
				continue
			}
			id := f.prefix + s.ID
			title := Localized(s.Title, e.locale)
			enabled, err := e.enabled(s, f)
			if err == nil && !enabled {
				continue
			}
			if err == nil {
				e.ui.Progress(id, title, "rollback")
				var out any
				out, err = e.execute(ctx, s, title, f)
				if err == nil {
					f.steps[s.ID] = out
				}
			}
			if err != nil {
				e.ui.Progress(id, title, "failed")
				e.recordStepError(id, true, err)
			} else {
				e.ui.Progress(id, title, "success")
			}
		}
		if target.undo != nil {
			if err := target.undo(); err != nil {
				e.recordStepError(f.prefix+target.id, true, err)
			}
		}
	}
}
func (e *execution) runSteps(ctx context.Context, f *callFrame) error {
	for _, s := range f.body {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.RollbackFor != "" {
			continue
		}
		id := f.prefix + s.ID
		title := Localized(s.Title, e.locale)
		enabled, err := e.enabled(s, f)
		if err == nil && !enabled {
			e.ui.Progress(id, title, "skipped")
			continue
		}
		index := len(e.started)
		if err == nil {
			// 先记录启动，再进入被调用的模板。回滚按启动顺序逆序执行。
			e.started = append(e.started, record{frame: f, id: s.ID})
			e.ui.Progress(id, title, "running")
			var out any
			out, err = e.execute(ctx, s, title, f)
			if err == nil && !e.finished {
				if s.Action == "finish" {
					e.finished = true
					e.result.Status = s.FinishResult
					e.result.Message = out.(string)
				} else {
					f.steps[s.ID] = out
				}
			}
		}
		if err != nil {
			e.result.Status = "failed"
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				e.result.Status = "cancelled"
			}
			e.recordStepError(id, false, err)
		}
		e.ui.Progress(id, title, e.result.Status)
		if enabled {
			e.started[index].status = e.result.Status
		}
		if err != nil || e.finished {
			return err
		}
	}
	return ctx.Err()
}

func Run(ctx context.Context, f Function, locale string, ui Interaction, tools ToolRuntime) RunResult {
	return RunWithExpressions(ctx, f, locale, ui, tools, NewExpressions())
}

// RunLocalized 分别使用规则语言解析作者文案，使用界面语言报告程序提示。
func RunLocalized(ctx context.Context, f Function, ruleLocale, uiLocale string, ui Interaction, tools ToolRuntime) RunResult {
	return runWithLocales(ctx, f, ruleLocale, uiLocale, ui, tools, NewExpressions())
}

func RunWithExpressions(ctx context.Context, f Function, locale string, ui Interaction, tools ToolRuntime, expr *Expressions) RunResult {
	return runWithLocales(ctx, f, locale, locale, ui, tools, expr)
}

func runWithLocales(ctx context.Context, f Function, ruleLocale, uiLocale string, ui Interaction, tools ToolRuntime, expr *Expressions) RunResult {
	e := &execution{
		ui: ui, tools: tools, expr: expr, locale: ruleLocale, uiLocale: uiLocale, templates: f.templates,
		result: RunResult{Status: "success", Outputs: map[string]any{}},
	}
	root := &callFrame{expressionScope: expressionScope{steps: e.result.Outputs}, body: f.Steps}
	e.runSteps(ctx, root)
	if e.result.Status == "success" && ctx.Err() != nil {
		e.result.Status = "cancelled"
		e.result.Message = ""
	}
	if e.result.Status == "success" {
		if err := tools.CleanupSuccess(); err != nil {
			e.result.Status = "failed"
			e.result.Message = ""
			e.result.Diagnostics = append(e.result.Diagnostics, "Could not clean up temporary directories: "+DiagnosticLogText(err))
		}
	}
	if e.result.Status != "success" {
		e.rollback(ctx)
	}
	return e.result
}
