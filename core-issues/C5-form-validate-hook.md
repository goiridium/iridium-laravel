# Forms: a form-level `Validate` hook that can fail fields

## What happens

A check that spans the whole form has nowhere to put its messages on the fields. Examples are a cross-field rule, a
database check over several fields, or a validation library the app already runs for its HTTP handlers.

- **No form-level hook validates.** The form hooks are `FillModel`, `FillState`, `MutateStateBeforeValidation`,
  `MutateStateBeforeFill`, `AfterFill`, `BeforeAction`, `Action` and `AfterAction` (`core/form/lifecycle.go:42-69`).
  None of them can put a message on a field.
- **`ctx.Fail` reaches one field only:** the one whose callback is running (`lifecycle.go:1887-1889`).
- **`BeforeAction` can't fail fields.** An error from it that isn't a `HaltError` drops the form
  (`core/form/halt.go:11-17`). A `Halt` shows one toast, with no messages on the fields.

The workaround is a hidden field whose `ValidateFn` reads a result computed once per request and cached in the
request's context. It works, but it's a hack.

## Proposal

```go
// core/form

// FieldErrors fails fields from a form-level check. Each key is a field's data
// path as the form names it ("Title", "Items[0].Name"); each value is that
// field's messages.
type FieldErrors map[string][]string

func (e FieldErrors) Error() string

// Validate registers a form-level check for submits. It runs once every
// field's own rules have passed and FormModel has built the model, before
// BeforeAction. Return FieldErrors to fail fields: the form renders again with
// the messages on them, and the action doesn't run. Any other error is handled
// as a BeforeAction error is.
func (fd *FormDefinitionResolvable[T]) Validate(fn func(ctx *ctxform.FormSubmit[T]) error) *FormDefinitionResolvable[T]
```

**Where it runs.** In `runActionLifecycle` (`lifecycle.go:1155-1243`), right after `FormModel()` succeeds
(`:1222-1232`) and before the prepared results are stored. So it also runs in `RunActionValidationLifecycle`
(`:1140-1142`), the validate-only pass that comes before a confirmation, and an invalid form never reaches a confirm
dialog.

**How messages land.** They go into `fieldFailures`, and the form resolves again, exactly as `failUndecodableFields`
does for values the model can't hold (`lifecycle.go:836-856`, `:875-885`, `:1223-1231`). The failed fields join the
touched set, as they do there.

**Not on live requests.** Like the action hooks, it runs only on a submit, so a database check runs once per submit,
not on every keystroke.

## To decide

1. **A key that names no field of the form,** such as a typo or a field the form leaves out: show those messages
   together in one danger notification, as `Halt` does, and log a warning. *Recommended*, since no message is lost.
   The alternative is to treat it as a programming error and fail the request.
2. **A message on a field the user can't change** (hidden, disabled or read-only): show it in that same
   notification, since the user can't act on it in place. *Recommended.*
3. **Whether `Validate` runs again** after `BeforeAction` changes state. *Recommended: no.* It checks what the user
   submitted, and `BeforeAction` derives state from input already checked.

## Tests

- A `Validate` that fails a top-level field and a repeater row's field shows both messages. `BeforeAction` and
  `Action` don't run.
- A key that names no field gives the notification and the warning.
- A non-`FieldErrors` error behaves as the same error from `BeforeAction` does: a `Halt` keeps the draft, and
  anything else fails the request.
- A live request doesn't call `Validate`. `RunActionValidationLifecycle` does.
- A form without `Validate` behaves as today.

## Size and files

S–M. The files are `core/form/{lifecycle.go,form_definition_resolvable.go,halt.go}`, AGENTS.md, and tests. It
breaks nothing.

Context: the Laravel for Go plugin, goiridium/iridium-laravel (its plan, Phase 5). There, `Validate` runs the app's
own Laravel form struct and maps Laravel's error keys (`items.0.name`) to Iridium's paths (`Items[0].Name`).

## Built

On the local branch `claude/laravel-hooks`, uncommitted. On the questions above: a message whose path names no field
goes to the nearest field holding it (`Items[0]` for `Items[0].Missing`, then `Items`); messages no field can show,
because no field holds their path or the fields that do aren't validated (hidden or locked), are shown together in one
danger notification, as `Halt` does. The hook runs once, on a submit whose fields all passed, before the action. Tests:
`core/form/validate_hook_test.go`.
