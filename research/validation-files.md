> Research report behind [INTEGRATION-PLAN.md](../INTEGRATION-PLAN.md), 2026-12-09: validation and file storage. Read-only research
> against go.laravel.com v0.3.0 and Iridium v0.3.0-alpha.5. Where this report and the plan differ, the plan is right
> (its §13 lists where).

# iridium-laravel: validation and file storage, research report

**Paths used below.** L/ = $GOMODCACHE/go.laravel.com@v0.3.0/; I/ = $GOMODCACHE/github.com/goiridium/iridium@v0.3.0-alpha.5/; P/ = iridium-laravel/.

**Iridium copies.** The local checkout goiridium/iridium is at tag v0.3.0-alpha.5 (HEAD 5f7a945) and has no uncommitted changes. Its core/, i18n/, config/ and AGENTS.md match the module copy exactly, so there are no differences to report **[source]**.

**Bottom line**
- **Validation:** use a form-level adapter (option b) that runs the app's own Laravel form struct. It needs one small core hook so a form-level check can put messages on fields. Keep a thin field-level helper (option a) as a second tool. Don't build resource-level derivation (option c) until Laravel exports rule metadata.
- **Database rules:** they already work on Bare routes. Only rules that need the logged-in user need the Web group.
- **Files:** a plugin `FilePondDriver` over `*storage.Disk` is feasible. Iridium core needs context plumbing and a single-file lookup (M).
- **Showing files:** use same-origin URLs, or a plugin proxy route for S3.
- **Temp uploads:** Iridium keeps handling them. Clean up with `Registrar.Ticks`, not the scheduler.

---

## Part A: Validation

### 1. The rule interface, and running Laravel validation outside a request

**The interface**
- `type Rule interface { Validate(ctx context.Context, field Field) error }` (L/validation/validation.go:58-60) **[source]**.
- `Field` exports only `Path string; Value any; Present bool`. Its run state is unexported (L/validation/field.go:58-81) **[source]**.

**One rule on one value works.** For example, `rule.Max(255).Validate(ctx, validation.Field{Path: "title", Value: s, Present: true})` returns `*validation.Failure{Rule: "max", Replace: {"max": "255"}}` with an empty `Message` (L/validation/rule/rule.go:87-119; validation.go:104-121) **[source]**. The limits:
- **Type comes from the value.** The value's own Go type decides how the rule measures it. Iridium's `[]string` must first be converted to the model field's type, or `Max(10)` on "5" counts characters instead of comparing the number (size.go:330-345) **[source]**. `fieldutil.ModelFieldType(t reflect.Type, path string) (reflect.Type, bool)` (I/core/field/fieldutil/model_path.go:127) gives that type **[source]**.
- **Cross-field rules break.** Field-pointer rules panic with "must be used inside validation.For" (rule.go:95-96). `Each` and `When` panic (rule.go:217, 237). `Confirmed` and `Distinct` need the run (field.go:568, 671-674) **[source]**.
- **No messages.** Message rendering is unexported (L/validation/messages.go:10-108), and `Failure.Error()` returns "the max rule failed" (validation.go:120) **[source]**.
- **Password returns several failures.** `rule.Password` returns an `errors.Join` of failures (rule/password.go:115-162) **[source]**.
- **Path must be the column.** `model.Unique[T]` and `model.Exists[T]` take the column from the last segment of `Path` and panic if it isn't a column (L/model/rule.go:269-334). So set `Path` to the snake_case column (L/db/scan.go:135) **[source]**.

**Smallest way to validate one field with Laravel's own messages**
- Call `(validation.Validator{}).Validate(ctx context.Context, in validation.Input) (validation.Errors, error)` (validation.go:283-349) with `Input{Target: ptr, Fields: []validation.FieldRules{spec}}`.
- `FieldRules` is a plain interface: `FieldSpec() (ptr any, rules []Rule, label, invalid string)` (L/validation/for.go:14-18). The plugin can implement it over a one-field `reflect.StructOf` value, because Laravel finds fields by address range (for.go:242-262) **[inferred; needs a spike]**.
- This gives English messages, `Bail`, and correct handling of optional fields. It still can't do cross-field rules.

**Whole struct**
- **Simplest:** `func Validate[S any](ctx context.Context, target *S, fields ...FieldRules) (Errors, error)` (validation.go:263-277). It reads values from the struct, and "zero values … count as missing for rule.Required" (docs validation.md, "Validating without a request", l.1808) **[docs]**.
- **Closer to a real form post:** `Validator{}.Validate(ctx, Input{Target: &f, Data: data})`. Here `data` has the shape Laravel builds for HTML forms: nested maps and lists, keyed by JSON names, with string leaves (L/web/input.go:99-133; web/validate.go:818-853) **[source]**.
- **The plugin must fill the struct itself.** Laravel's binder is unexported (web/validate.go:832) **[source]**.
- **`Rules(*web.Request)` forms are out for now.** They need a `RuleResolver` (validation.go:203-210). Laravel's own resolver is unexported (web/validate.go:772-788), and validation panics without one (validation/structs.go:560-591) **[source]**. Plugin v1 should support `Rules() validation.Rules` only.

**Errors.** `type Errors []FieldError{Field string; Messages []string}`, with `Messages(path string) []string`, `All() iter.Seq2[string, []string]` and `Add(path, message string)` (validation.go:133-174). Keys are dotted JSON paths such as `items.0.name` (docs validation.md "Validation error responses", l.266-286) **[source/docs]**.

### 2. Rule mapping

**How to read the table**
- Iridium builder methods add both the browser attribute and the server rule (I/core/field/fields/input_concrete.go:227-268; I/view/blocks/fields/text_input.templ:71-106). The asterisk comes from I/view/blocks/fields/field_wrapper.templ:29 **[source]**.
- Rules added through `.Rules(...)` or `AddRule` (I/core/field/base_field_rules.go:22) change nothing in the UI.
- "Laravel" in the last column means no faithful Iridium equivalent exists. Run Laravel's rule: with the field helper for single-value rules, otherwise at form level.
- Laravel rules live in L/validation/rule/.

| Laravel rule | Iridium equivalent | UI effect | Fidelity / how it runs |
|---|---|---|---|
| `Required` (presence.go:13) | `.Required()` → `rules.Required()` (general.go:34) | asterisk + `required` | Same: whitespace-only fails in both **[source]** |
| `Filled`, `Present`, `Missing` | none | none | Laravel, form level (key presence) |
| `Prohibited` | `rules.Prohibited()` (general.go:53) | none | Close **[inferred]** |
| `Accepted`, `Declined`, `Boolean` | `rules.Accepted/Declined/Boolean` (booleans.go:25-61); Switch field | toggle | Close; check the accepted value sets **[inferred]** |
| `Min/Max/Between/Size` on text | `.MinLength/.MaxLength/.Length` (input_resolvable.go:376-406), `rules.LengthBetween/ExactLength` | `minlength`/`maxlength` | Exact: both count runes (size.go:330-345; general.go:114-130) **[source]** |
| Same, on numbers | `.Number()/.Integer()` + `.MinValue/.MaxValue` (input_resolvable.go:110-146, 352-374) | `type=number`, `min`/`max` | Exact for inclusive bounds |
| Same, on lists | `rules.ArrayCount/ArrayMinCount/ArrayMaxCount/ArrayCountBetween` (arrays.go:94-190) | none | Close |
| `Max` on files (KB) | `.FileRules(rules.MaxFileSize(kb*1024))` (files.go:38) | none | Unit changes from KB to bytes |
| `Numeric`, `Integer` | `.Number()`, `.Integer()` (implicit `rules.Numeric/Integer`) | `type=number` | Close |
| `Decimal`, `DecimalBetween` | `rules.Decimals(max)` (numbers.go:59), maximum places only | none | Laravel for a minimum number of places |
| `MultipleOf` | `.NumericStep(n)` → `StepFrom` (input_concrete.go:241-249) | `step` | Steps count from min |
| `GT/GTE/LT/LTE(&other)` | none (Iridium's `GreaterThan` etc. take constants, numbers.go:250-325) | none | Laravel, form level |
| `Digits(n)` | `rules.Digits(n)` (numbers.go:151) | none | `DigitsBetween/MinDigits/MaxDigits`: Laravel |
| `Alpha/AlphaNum/AlphaDash` | `rules.Alpha...` is ASCII-only (strings.go:20-30); Laravel accepts Unicode letters and marks (text.go:42-56) | none | **Don't map.** Laravel **[source]** |
| `ASCII/Lowercase/Uppercase/StartsWith/EndsWith/Doesnt*` | Same-named rules (strings.go:176-335) | none | Likely equal **[inferred]** |
| `In/NotIn` | Select/Radio options; `rules.In/NotIn([]string)` (strings.go:467-509) | option list | Enums need text conversion |
| `Same(&other)` | `.Same(other string)` (input_resolvable.go:917) | none | OK (Iridium path) |
| `Different`, `Confirmed` | none | none | Laravel, form level (`Confirmed` needs an `x_confirmation` field, text.go:73-76) |
| `Email` | `.Email()` (input_resolvable.go:70) | `type=email` | Differ: Laravel accepts Unicode local parts and international domains and rejects IP literals (format.go:28-37); Iridium uses net/mail (strings.go:366-380). Use the builder for the UI and Laravel as the authority |
| `URL`, `URLSchemes` | `.URL()`; `rules.URL(schemes...)` (strings.go:394) | `type=url` | Close |
| `Regex/NotRegex` | `rules.Regex/NotRegex` (strings.go:91-104) | none | `.Pattern()` matches the whole value (input_resolvable.go:231-246); use it only for patterns that are already anchored |
| `IP`, `JSON`, `HexColor` | `rules.IPAddress/JSON/HexColor` (strings.go:419, 585, 627); Color field | color picker | `IPv4/IPv6/MACAddress/UUID/ULID/Base64/UUIDVersion/Timezone`: Laravel |
| `Date`, `DateTime`, `DateFormat` | Time field + `rules.Date/DateTime` (dates.go:74-94) | picker | Text formats differ; run Laravel on the typed value |
| `After/AfterOrEqual/Before/BeforeOrEqual/DateEquals` | `.DateAfter...DateEquals` (time_resolvable.go:1341-1389); `.MinDate/.MaxDate` (733-749) | picker bounds (MinDate/MaxDate) | Constant: map. `&otherField`: form level |
| `AfterToday` etc. | `.DateAfterFn` + `.MinDateFn` | picker bounds | Laravel compares UTC calendar dates (date.go:41-48) |
| `File/Image/Mimes/Extensions` | `.FileRules(rules.AllowedMIMETypes/AllowedExtensions)` (files.go:79, 125) | none | Iridium sniffs the MIME type on upload |
| `Distinct/Contains/DoesntContain` | `rules.ArrayDistinct/ArrayContains/ArrayDoesntContain` (arrays.go:12-68) | none | `AllowedKeys/RequiredKeys`: Laravel |
| `rule.Unique/Exists`, `model.Unique[T]/Exists[T]` | none | none | Field helper using the request context (§3) |
| `rule.Password`, `hash.Password` | `.Password()` (input_resolvable.go:76) | `type=password` + reveal | Laravel (reads `Options.Password` from the context, password.go:164-177) |
| `auth.CurrentPassword` | none | none | Laravel; Web group only (auth/auth.go:160-167) |
| `rule.Func`, custom rules | `.ValidateFn` (input_resolvable.go:944) | none | Wrap directly |
| `When`, `Bail`, `Each`, `Message` | `RequiredFn`/`rules.Conditional`, `rules.Bail` (general.go:234) | none | `When`/`Each` only work inside `For`, so form level |

### 3. Database rules: can an Iridium rule reach the request?

- **Not by contract.** `ICtxRule` offers only `Get/GetArr/GetRaw/GetRawArr/WillValidate` (I/core/context/ctxrules/rules.go:5-11) **[source]**.
- **In practice, yes.** The engine always passes the field's own `*ctxform.Field[T]` (I/core/field/rule_adapt.go:14-16). That type reaches `GetRequest() *http.Request` (I/core/context/ctxbase/context.go:33) **[source]**. Core's own i18n already relies on this by checking `interface{ GetRequest() *http.Request }` (I/i18n/translator.go:289-307) **[source]**.
- **`ValidateFn` is the better route.** Its callbacks receive the typed `*ctxform.Field[T]` (I/core/rules/types.go:28), which has both `GetRequest()` and `Record() (*M, error)` (I/core/context/ctxform/form_submit.go:352). That is enough for `model.Unique[T]().Ignore(record)` **[source]**.
- **Laravel's app scope is on every request, not just the Web group.** The kernel attaches it to every request (L/laravel.go:613; L/scope.go:46-58), and `db.From` reads it (L/db/context.go:31-43) **[source]**. So Unique, Exists and Password already work on Bare mounts. Only rules that need the session guard need Web: `auth.CurrentPassword` panics without a guard (L/auth/auth.go:160-167) **[source]**. P/README.md "Next" item 3 overstates the Web requirement.
- **Minimal core change (Iridium core, S, framework-neutral).** In `ctxrules` add `type RequestContexter interface{ GetRequest() *http.Request }` and `func Context(ctx ICtxRule) context.Context`, which falls back to `context.Background()`. Add a test that pins that the engine's context implements it. Adding the method to `ICtxRule` itself would break outside implementers.
- **Risk: query cost.** An action request marks every field touched, so touched fields revalidate on every later request (I/core/form/lifecycle.go:1172-1180). A DB rule therefore queries on each pass, and the field context doesn't say whether this is a live update or a submit **[inferred]**.

### 4. Adapter API

**(a) Field level**
```go
func Rules(rs ...validation.Rule) *rules.Rule                                     // → .Rules(...)
func Check[T core.Model](rs ...validation.Rule) rules.CustomValidationCallback[T] // → .ValidateFn(...)
```
- **For:** live feedback, no core change.
- **Against:** no cross-field rules, `Each` or `When` (they panic). No UI hints. Type conversion and message rendering must be rebuilt (§1). It also becomes a second source of truth next to the app's HTTP forms.
- **Effort:** M.

**(b) Form level (recommended)**
```go
func ValidateWith[M any, F any](opts ...Option) func(ctx *ctxform.FormSubmit[M]) error
// Options: Map(func(m *M, f *F)), Prepare(func(ctx *ctxform.FormSubmit[M], f *F) error), Authorize()
```
How a submit runs:
1. Call `FormModel()` (form_submit.go:428) and copy the result into `F` by matching Go field names, or through `Map`.
2. `Prepare` sets unexported fields such as the record for `Ignore`. The docs recommend this pattern for forms (docs validation.md l.670) **[docs]**.
3. Build `Data` from the *typed* values, written out in Laravel's text forms (RFC 3339, `2006-01-02`), not from Iridium's raw state **[inferred]**.
4. Run `Validator{}.Validate(reqCtx, Input{Target: &f, Data: data})`.
5. Map each error key to an Iridium path, e.g. `items.0.name` → `Items[0].Name`, by walking F's json tags. Iridium names fields by their Go names (I/AGENTS.md:128) **[source]**. Keys that match no field become a form-level toast via `Halt`.

- **For:** one source of truth (the same struct the app's HTTP handlers use). Full semantics, including cross-field rules, DB rules and Password, with Laravel's own messages.
- **Against:** feedback only on submit, and keeping the M ↔ F mapping right.

**Core hook needed for (b) (Iridium core, S–M).** Today there is no form-level validation hook:
- The form hooks are only FillModel, FillState, MutateStateBeforeValidation, MutateStateBeforeFill, AfterFill, BeforeAction, Action and AfterAction (I/core/form/lifecycle.go:40-70).
- `ctx.Fail` records a message only against the current field (lifecycle.go:1887-1889).
- A `BeforeAction` error that isn't a `Halt` drops the form (I/core/form/halt.go:11-17) **[source]**.

Proposal:
```go
type FieldErrors map[string][]string // Iridium data path → messages
func (fd *FormDefinitionResolvable[T]) Validate(fn func(ctx *ctxform.FormSubmit[T]) error) *FormDefinitionResolvable[T]
```
Run it in `runActionLifecycle` after `FormModel()` succeeds and before the action (lifecycle.go:1213-1230). Record `FieldErrors` into `fieldFailures` and re-resolve the form, the same way `failUndecodableFields` already does (lifecycle.go:839-857, 876-884, 1219-1226).

Workaround without the hook: a hidden per-field `ValidateFn` that reads a per-request cached result. The plugin can store the cache in the request context by wrapping `p.mux`, which plugin.go mounts itself **[inferred]**. It's hacky.

**(c) Resource level.** Deriving builders such as `Required` or `MaxLength` from F's rules would mean reading Laravel's unexported rule fields (`name`, packed `boundA/boundB`; L/validation/rule/rule.go:57-75; size.go:333-345) through reflection, which is fragile.
- **Upstream Laravel (flag only):** export rule metadata, e.g. `func (c Check) Name() string` and `Params() map[string]string`.
- Until then, the app writes the UI builders by hand, and Laravel stays the authority.

**Messages and language**
- Laravel's messages are English only, with the field name filled in. There is no localisation in the source (L/validation/messages.go:204+) or the docs (docs validation.md "Customizing messages", l.1588) **[source/docs]**.
- Iridium's messages are localised (9 languages, I/i18n/translations/) and don't name the field ("This field is required", en.go:5-95) **[source]**.
- With (b), "The title field is required." sits next to Iridium's own wording.
- Options:
  - Accept it, and set labels with `rule.Field(...).Label` so they match Iridium's labels.
  - Wrap each rule so it fills `Failure.Message` from Iridium's i18n keys. The wrapper must forward `Implicit` and `ResolveField` (rule.go:122-128) **[inferred]**.
- This is an owner decision.

**Recommendation:** (b) as the primary path, plus a thin (a) for live single-field checks.

### 5. Should the plugin honour form `Authorize(r) error`?

- **What Laravel does.** It calls `Authorize(r *web.Request) error` on the form and its embedded structs before binding (L/web/validate.go:150-196; docs validation.md l.439-594) **[source/docs]**.
- **Why the plugin can't call it as-is.** No exported API returns the `*web.Request` from a context. It sits in an unexported scope (L/scope.go:232-235), and the only accessor is unexported (L/view/view.go:211). `web.NewRequest` builds a fresh request with a different scope (L/web/request.go:162-166) **[source]**.
- **How the plugin could capture it.** Add a route middleware on the mount (`(*routing.Route).Middleware`, L/routing/router.go:384) that calls `next(r.WithContext(context.WithValue(r.Context(), key{}, r)))` (web/request.go:170-172). The raw handler then serves that request's `r.Request` (L/web/standard.go:17-24) **[source; end-to-end inferred]**.
- **Recommendation: don't honour it by default.** `Authorize` methods read the app's own route parameters, such as `r.PathValue("post")`, which Iridium routes don't have **[inferred]**. Instead, use Laravel policies inside Iridium's access hooks:
  - `CanAccess(fn func(ctx *ctxpanel.PanelPage) bool)` (I/core/resource/resource.go:75)
  - `auth.Authorize[U any, A ~func(ctx context.Context, user *U) error](ctx context.Context, ability A) error` (L/auth/policy.go:126)
  - `auth.Can` (L/auth/policy.go:113) and `auth.User[U]` (L/auth/auth.go:70) **[source]**
- **Opt-in.** An `Authorize()` option on (b) that turns a denial into `ctx.Halt` (form_submit.go:343). S, plugin.

---

## Part B: Files

### 6. Storing uploads on a Laravel disk

- **Iridium is not hard-coded to the local filesystem.** `NewFileUpload[T core.Model](name string, drivers ...files.FilePondDriver)` (I/core/field/fields/file_upload_resolvable.go:50; demo alias P/demo/iridium/resources/post_resource/resource_iridium.go:95). A custom driver ignores the path config (I/config/config.go:152-158) **[source]**.

**What to implement** (I/core/files/interfaces.go:10-31):
```go
Process(files []*FileMetadata, tmpDirectory string) (string, error)
ProcessForOwner(files []*FileMetadata, tmpDirectory, owner string) (string, error)
MoveProcessed(fileUID, filePath string) error
MoveProcessedForOwner(fileUID, filePath, owner string) error
Revert(fileUID, tmpDirectory string) error
RevertForOwner(fileUID, tmpDirectory, owner string) error
Load(w http.ResponseWriter, r *http.Request, fileUID, targetedPath string) error
Delete(fileUID, storageDirectory string) error
FindFileByUUID(fileUID string, searchDir ...string) (fullPath, fileName string, err error)
ListStorageFiles(dir string) (map[string]*FileReadData, error)
ListTempFiles(dir string) (map[string]*FileReadData, error)
ListTempFilesForOwner(dir, owner string) (map[string]*FileReadData, error)
CountStorageFiles(dir string) (int, error)
CountTmpFiles(dir string) (int, error)
```

**Mapping onto `*storage.Disk`** (L/storage/) **[source; mapping inferred]**:

| Driver method | Disk call |
|---|---|
| `Process` | `WriteStream(ctx, path, r io.Reader) error` (storage.go:271), reading from `FileHeader.Open()` (I/core/files/metadata.go:28) |
| `MoveProcessed*` | `Move(ctx, path, destination string) error` (transfer.go:21): server-side on S3, a rename locally (transfer.go:95-108) |
| `Revert*`, `Delete` | `Delete` (storage.go:388) |
| `List*`, `Count*` | `Files(ctx, dir) iter.Seq2[string, error]` (storage.go:400) + `Stat` (storage.go:335) |
| `Load` | `ReadStream` (storage.go:255) + `http.ServeContent` |

**Gaps**
1. **No context.** 13 of the 14 methods take no context. Disks from `storage.Use` resolve from the context and panic without an app scope (L/storage/context.go:218-238). The fallback is `storage.New(cfg config.Filesystems, basePath string, logger *slog.Logger) (*Disk, error)` at Register (storage.go:96). That creates a second set of disks with no URL generator (`WithURLs`, storage.go:243) and no request cancellation **[source/inferred]**.
2. **Core lists a whole directory to check one file.** It calls `ListStorageFiles` on every upload-field render and submit (I/core/field/fields/file_upload_resolvers.go:71; I/core/form/form_resolvers.go:200, 227; form_state_transport.go:994-1036) **[source]**. On S3 that is a LIST over every object under the path, on every request **[inferred]**.
3. **`FindFileByUUID` returns a local "fullPath".**
4. **File ID format is the driver's choice.** Core only requires the ID to be a single path segment (I/core/files/util/util.go:8-10). UUID parsing happens only in `LocalFileUploader` (local_file_upload.go:160, 218, 230-233). So the driver can use `<uuid>.<ext>` IDs stored at `{dir}/{id}`, which makes lookups and URLs O(1). The original filename then needs a sidecar file or is dropped **[inferred]**.

**Smallest core change (Iridium core, framework-neutral, M).** Two optional interfaces in `core/files`:
- `type ContextBinder interface{ WithContext(ctx context.Context) FilePondDriver }`. Core binds the request context at each driver call: about 8 call sites, the ones above plus lifecycle.go:1624-1655 and file_net.go:212.
- `type FileStater interface{ StatStorageFile(fileUID, dir string) (*FileReadData, error) }`, used wherever core checks a single ID.

`LocalFileUploader` stays unchanged.

**Plugin driver:** M. Risks are listing cost and migrating existing local files.

### 7. Showing files from a Laravel disk

**Hooks**
- `ImageColumn(name).PathFn(func(ctx *ctxdriver.TableCell[T]) string)` and `.StateFn(func(value string, ctx *ctxdriver.TableCell[T]) string)` (I/core/table/column/columns/image_column_resolvable.go:32, 77).
- `DisplayImage(name).URLFn(func(value string, ctx *ctxform.Field[T]) string)` (I/core/field/display/image.go:66).
- Both contexts reach `GetRequest()` (TableCell → Column → Table → ctxbase.Context; I/core/context/ctxdriver/table_cell.go:10-17, column.go:13-25) **[source]**. So `storage.Use(d).URL(req.Context(), key)` works.

**Choices**
- **Public disk.** `URL(ctx, path) (string, error)` returns `/storage/...` on the same origin (storage.go:473-503; docs filesystem.md "The public disk", "File URLs"). Safe under the CSP, but anyone with the link can fetch the file **[source/docs]**.
- **Private local disk with a mount.** `TemporaryURL(ctx, path, lifetime time.Duration) (string, error)`, signed with the app key, same origin (storage.go:511-524) **[source]**. Safe under the CSP. The link works for anyone who has it until it expires, and a new URL on each render defeats browser caching **[inferred]**.
- **S3 or Cloud.** URLs point at the bucket's host. When Iridium's `CSPMode` is on, its policy is `img-src 'self' data:` with no extension point (I/network/middleware/headers.go:44-64), so images are blocked **[source]**. Core flag (S): a configurable extra `img-src`.
- **Iridium's own route.** Only the form upload route serves stored files, with checkpoint, ownership and visibility checks (I/core/form/file_net.go:40-226). It works inside forms only **[source]**.
- **Plugin proxy route.** `GET {mount}/files/{disk}/{key...}` → `web.DiskFile(disk *storage.Disk, path string) *Response` (L/web/disk.go:23), after an access check. Same origin, can be authorised, and works with S3 and the CSP. File bytes pass through the app **[inferred]**.

**Recommendation:** per-callback helpers (`ColumnURL[T]`, `DisplayURL[T]`) that pick `URL` for public disks, `TemporaryURL` for private local disks, and the proxy for S3 under `CSPMode`. M.

### 8. Temporary uploads and cleanup

- **Keep Iridium's temp flow.** Iridium stores drafts per owner under `{tmp}/{path}/.drafts/{owner}` and promotes them on save (`MoveProcessedForOwner`, I/core/form/form_resolvers.go:329) **[source]**.
- **Laravel has no temp-upload store.** Its only related feature, `TemporaryUploadURL` (storage.go:530), uploads straight to the bucket. That skips Iridium's server-side size and MIME checks (I/core/files/metadata.go:18-29) and conflicts with `connect-src 'self'` **[inferred]**.
- **Where temp files live:**
  - Single server: keep temp on the local filesystem and stream it to the disk on save.
  - Several servers: keep temp under a prefix on the target disk and `Move` on save (server-side on S3) **[inferred]**.

**Cleanup**
- **Iridium's janitor.** `func (l *LocalFileUploader) StartJanitor(path string, intervals ...time.Duration) *LocalFileUploader` (I/core/files/janitor.go:29) is a goroutine that nothing starts (I/AGENTS.md:571-587 tells apps to start it at boot), and it only walks local folders. The sweep function `cleanupOldFiles` is unexported (janitor.go:76-93) **[source]**.
- **Ticks (recommended for local temp).**
  ```go
  r.Ticks(laravel.Tick{Name: "iridium:temp-sweep", Every: time.Hour, Jitter: 5 * time.Minute,
      When: func(h laravel.Host) bool { return h.Kind == laravel.HostServer }, Run: sweep})
  ```
  Ticks run inside `serve` with no cron, and the context carries the app (L/package.go:359; L/ticks.go:19-118; docs scheduling.md l.307) **[source/docs]**. Each server cleans its own folder.
- **Schedule.** `r.Schedule(func(ctx context.Context, s *schedule.Schedule) { s.Call("iridium:temp-sweep", sweep).Hourly().OnOneRunner() })` (package.go:368; schedule/schedule.go:128; schedule/task.go:128). It needs cron running `schedule:run`, or `schedule:work` (docs scheduling.md l.131-148) **[docs]**. Only worth it when temp files sit on a disk shared across servers.
- **Avoid starting the janitor in `Register`.** It would also run in every CLI command **[inferred]**.
- **Core change (S):** export a one-shot `SweepTemp(olderThan time.Duration) error`. Otherwise the plugin re-implements about 20 lines.

---

## Changes, where they land, effort and risk

| Change | Lands in | Effort | Main risk |
|---|---|---|---|
| Form `Validate` hook + `FieldErrors` | Iridium core | S–M | Path mapping for repeaters and hidden/disabled fields |
| `ctxrules.Context` / `RequestContexter` | Iridium core | S | Small; makes rules aware of HTTP |
| `ValidateWith[M,F]` + path mapping + `Prepare` | plugin | M | M↔F drift; how `Data` is typed |
| Field helper `Rules`/`Check` | plugin | M | Matching Laravel's message wording |
| Middleware that captures the request; `Authorize()` option | plugin | S | Route parameters differ |
| Export rule metadata (`Check.Name/Params`) | upstream Laravel (flag only) | n/a | n/a |
| Driver context binding + single-file stat | Iridium core | M | ~8 call sites |
| Laravel-disk `FilePondDriver` | plugin | M | Listing cost; migrating local files |
| URL helpers + proxy route | plugin | M | Caching; authorisation |
| CSP `img-src` extension | Iridium core | S | Widens the policy |
| Temp-sweep Tick + exported sweep | plugin + core | S | Temp files across several servers |

## Open questions for the owner

1. Will each resource keep a Laravel form struct shared with HTTP handlers? This decides (b) versus (a).
2. Are English-only Laravel messages acceptable in non-English panels?
3. Is submit-only feedback enough for DB rules such as Unique, or do they need live validation?
4. Single server or several? Is S3/Cloud in scope? Will `CSPMode` be on?
5. Should model columns store Laravel disk paths (Laravel convention) or Iridium file IDs?
6. Do existing locally stored Iridium files need migrating?
7. Is core willing to formalise request access for rules and contexts for file drivers?

