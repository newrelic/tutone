
### Package Schema

The following YAML schema facilitates adding and updating Go package in a project.

```yaml
name: string, required                              # The top-level name of the GraphQL endpoint scope - example: "alerts"

path: string, required                              # Directory path to generate (Required) - example: "pkg/alerts"

import_path: string, optional                       # Full Go import path of the package - example: "github.com/newrelic/newrelic-client-go/v2/pkg/alerts"

imports: []string, optional                         # Optional array of Go package imports to inject. - example: "- encoding/json"

generators: []string, required                      # Which generators to utilize. At least one of [typegen, nerdgraphclient, command]

commands: []object, optional                        # Commands for the `command` generator. Keys: name, fileName, shortDescription, longDescription, example, inputType, clientPackageName, clientMethod, path, subcommands, and flags (name, type, defaultValue, description, variableName, required)

file_name: string, optional                         # Stem for {{.FileName}} in a generator's fileName template. Default: name. Set it when the file on disk is spelled differently, e.g. name "agentApplications" with file_name "agentapplications"
go_package_name: string, optional                   # Identifier on the generated `package` line. Default: name lower-cased. Example: name "scorecards" written into package "servicearchintelligence". See "Package and client type names" below
client_type_name: string, optional                  # Receiver type of the generated client methods. Default: name with its first letter upper-cased. Example: "OrganizationManagement". See "Package and client type names" below
preserve_hand_written: bool, optional               # Default true. See "Hand-written code in generated files" below
derive_from_existing: bool, optional                # Default true. When the package's files exist, read them and configure the generation so hand edits survive it. See "Deriving from the existing code" below
keep_removed_fields: bool, optional                 # Default false. Keep the struct fields and enum values the existing types file has and the schema no longer lists, each marked with a note that the schema does not list it. Needs preserve_hand_written. See "Fields and values the schema dropped" below
accept_type_changes: bool, optional                 # Default false. Accept the changes the schema made to existing types (a field that became a list or a single value, took another scalar or named type): they are generated from the schema and listed as accepted_changes in the report, instead of failing as changed_existing. Code that uses them has to be updated. See "Accepting schema type changes" below
optional_scalar_pointers: bool, optional            # Default: on when the generation keeps the shape of the fields the package already has (derive_from_existing and preserve_hand_written), off otherwise. Generate a nullable boolean, number or list of scalars of an input type as a pointer, so false, 0 and an empty list can be sent. See "Optional scalar inputs" below
optional_input_pointers: bool, optional              # Default true. Generate a nullable, non-list input-object field of an input type as a pointer, so an unset one is left out of the request. A field's own `pointer: false` wins. See "Optional nested inputs" below

# Queries schema: The GraphQL queries you want to generate code for. Requires the `nerdgraphclient` generator.
queries: []object, optional
  - path: []object, required                        # The path to follow for the query - example: ["actor", "cloud"] maps to actor.cloud GraphQL query scope
    endpoints: []object,                            # The endpoints to generate code for.
      - name: string, required                      # Must be endpoints under the associated query path - example: "linkedAccounts" (under cloud query scope)
        max_query_field_depth: int, optional        # Max recursion iterations for inferring required arguments and associated types. Typically is set to 2
        include_arguments: []string, optional       # Optional query arguments that are always sent, even at the zero value of their type. Every argument the method takes is declared in the query whether or not it is listed. See "Optional arguments" below
        exclude_fields: []string, optional          # Fields to leave out of the query
        exclude_arguments: []string, optional       # Optional arguments to leave out of the Go method and the query, e.g. "isCanceled". A name the endpoint does not take, or that the API requires, is an error
        method_name: string, optional               # Complete Go method name, default "Get" + name. Set on endpoints that share a name under different paths, e.g. "GetDestinationsAccount"; without it they are named from the existing code or from their path, see "One endpoint name under several paths" below
        argument_go_types: object, optional         # Map of GraphQL argument name to the Go type of its parameter, e.g. cursor: "*string". An unknown name is an error
        rename_arguments: object, optional          # Map of GraphQL argument name to Go parameter name. An unknown name is an error
        update_existing: bool, optional             # Take the signature the schema gives this endpoint now, as configured here, instead of keeping the existing method's parameters. See "Existing method signatures" below
        additional_arguments_method: bool, optional # The schema has gained arguments on an endpoint the package has a method for: leave that method as it is and generate <Method>WithAdditionalArguments that takes every argument. See "New arguments on an existing method" below
        include_optional_arguments: bool, optional  # Declare every optional argument in the query and take each as a pointer (a slice for a list) a caller can leave unset; an unset one is not sent. For endpoints a package adds: it changes parameter types. See "Optional arguments" below
        context_method_name: string, optional       # Name of the context.Context variant for templates that generate one. Default: method_name + "WithContext". Example: "GetDestinationsWithContextAccount"
        include_implementations: []string, optional # Keep only these implementations of the interface this endpoint returns, for this package only
        keep_existing: bool, optional               # Do not generate this endpoint: its methods and query constant stay in the file as hand-written code. See "Hand-written code in generated files" below
        argument_type_overrides: []object, deprecated # Accepted so existing configs load, but ignored on endpoints (only mutations use it). A warning is logged; remove it

# Mutations schema: The GraphQL mutations you want to generate code for. Requires the `nerdgraphclient` generator.
mutations: []object, optional
  - name: string, required                          # The name of the mutation to generator code for - example: "alertsPolicyCreate"
    max_query_field_depth: int, optional            # Max depth of the result fields the mutation's query selects. Typically is set to 2
    argument_type_overrides: object, optional       # A key:value map of where the key is the argument name and the value is the GraphQL type override
    exclude_fields: []string, optional              # A list of fields to exclude from the mutation
    exclude_arguments: []string, optional           # Arguments to leave out of the Go method and the query, e.g. an optional `version` that must not be sent when unset. An unknown name is an error
    argument_go_types: object, optional             # Map of GraphQL argument name to the Go type of its parameter, e.g. cursor: "*string". An unknown name is an error
    include_optional_arguments: bool, optional      # Take each optional argument as a pointer (a slice for a list) a caller can leave unset; an unset one is not sent. For mutations a package adds: it changes parameter types. See "Optional arguments" below
    rename_arguments: object, optional              # Map of GraphQL argument name to Go parameter name. Go keywords get a safe name automatically ("type" becomes "typeArg"); this chooses a different one. An unknown name is an error
    update_existing: bool, optional                 # Take the signature the schema gives this mutation now, as configured here, instead of keeping the existing method's parameters. See "Existing method signatures" below
    additional_arguments_method: bool, optional     # The schema has gained arguments on a mutation the package has a method for: leave that method as it is and generate <Method>WithAdditionalArguments that takes every argument. See "New arguments on an existing method" below
    keep_existing: bool, optional                   # Do not generate this mutation: its method and query constant stay in the file as hand-written code. See "Hand-written code in generated files" below

# Types schema: The GraphQL types to use for generating Go types. Requires the `typegen` generator
types: []object, optional
  - name: string, required                          # The type to generate
    field_type_override: string, optional           # Go type to use for fields of this type instead of a generated one - example: "common.EntityGUID"
    skip_type_create: bool, optional                # Skips creating the Go type. Usually specified along with `field_type_override`. See "Unions" below for a union
    skip_fields: []string, optional                 # A list of fields to exclude from the Go type
    create_as: string, optional                     # Used when creating a new scalar type to determine which Go type to use
    interface_methods: []string, optional           # List of additional methods that are added to an interface or union definition. The methods are not defined in the code, so must be implemented by the user.
    generate_struct_getters: bool, optional         # Generates a getter for each field, e.g. GetName() for name
    struct_tags: object, optional                   # Tags on every field: tags, e.g. ["json", "yaml"], and omitempty (false leaves omitempty out). An entry in fields overrides one field
    include_implementations: []string, optional     # For an interface or union type: keep only these implementations (members), for this package only. A name that is not one of them is an error. An interface's decoder returns the others as the interface's own struct, see "Narrowed interfaces" below
    keep_existing: bool, optional                   # Keep this type's declaration in the existing file exactly as it is, as if it were marked DO NOT REGENERATE, and its methods and companion declarations too. See "Hand-written code in generated files" below
    fields: []object, optional                      # Per-field overrides. An entry naming a field the type does not have is an error
      - name: string, required                      # GraphQL field name, e.g. "enabled"
        pointer: bool, optional                     # true makes the Go type a pointer. Ignored for interface-typed fields
        omitempty: bool, optional                   # true adds, false removes, `omitempty` on this field's struct tags
        go_type: string, optional                   # Replaces the whole Go type, slice and pointer markers included
        go_name: string, optional                   # Replaces the Go field name
        alias: string, optional                     # Selects the field as "<alias>: <field>" in every document that selects it of this type, and names its json tag so. For a field two implementations of an interface declare with different types. See "Field aliases" below
```

### Unknown keys

A key that is not in this schema fails loading and the error names it, for example
`field pacakge_path not found in type config.PackageConfig`. Before this, a misspelled key was
ignored and the output silently differed from what the config asked for.

### Hand-written code in generated files

When a generated file already exists, regenerating it keeps:

- every top-level declaration (function, method, type, const, var) the generator does not produce, and
- every declaration marked `DO NOT DELETE` or `DO NOT REGENERATE` (any case), exactly as written. The marker
  can be anywhere in the declaration: its doc comment, a field comment or its body. If the generator also
  produces a declaration of that name, the existing text replaces it, in place. A marker does not count when
  the newly generated declaration contains the same phrase, because a description from the schema can say
  "do not delete" about something else, and
- every type set to `keep_existing: true` that the file declares, exactly as written, as if it were marked,
  and what the templates declare for it: its methods (getters, `Implements...`, `UnmarshalJSON`) whether the
  receiver is the type or a pointer to it, an enum's `<Name>Types` variable, and an interface's
  `<Name>Interface` type and `Unmarshal<Name>Interface` function. Each is kept only if the file declares it,
  and generated normally otherwise. The type is still expanded, so types that refer to it are generated as
  before.

Everything else is replaced by the newly generated version. Imports the kept code needs are carried over.
If the existing file does not parse, generation fails and the file is left as it was.

A declaration the generator used to produce and no longer does (for example a type removed from the config)
cannot be told apart from hand-written code, so it is kept as well. To drop such leftovers, set
`preserve_hand_written: false` for the package, or delete them by hand.

A mutation or endpoint set to `keep_existing: true` is not generated, and it takes no part in the check for
two methods with one name. Its methods and query constant stay in the file as hand-written code, by the first
rule above. The types it uses, and an endpoint's response struct (in the types file, read by the hand-written
methods), are still generated. Set it on both of two endpoints that share a name under different paths and were
renamed by hand, such as `destinations` under `[actor, account, aiNotifications]` and
`[actor, organization, aiNotifications]`, which otherwise fail with
`method "GetDestinations" is generated more than once`.

`keep_existing` needs `preserve_hand_written` to be true, as it is by default. Otherwise the file is replaced
as a whole, and loading the config logs a warning.

### Deriving from the existing code

With `derive_from_existing` on, which is the default, a package whose files already exist is generated in passes,
so that every hand edit survives without being listed in the config. Explicit config always wins over what is
derived. It needs `preserve_hand_written`; a package without it, or whose directory has no Go files, is generated
in one pass as before.

1. The package names are read from the existing files (`file_name`, `go_package_name`, `client_type_name`), since
   they decide which files the next passes write.
2. Pass 1 generates with the configured options into a copy of the package directory. Nothing in the real
   directory changes.
3. The existing `types.go` and `*_api.go` are compared with the pass 1 output. This gives, for the types, the
   pointer, `omitempty`, `go_type`, `go_name` and `alias` of fields, types the package takes from another package
   (`skip_type_create` with `field_type_override`), scalars (`create_as`) and `keep_removed_fields`; for the
   methods, `exclude_arguments`, `argument_go_types` and `rename_arguments` (see "Existing method signatures").
4. Pass 2 generates with the derived config into another copy. `ReviewExisting` compares its output with the
   existing code and names the declarations to keep (see `generate --report`). A declaration it names that
   equals what the template alone writes, without the rewrites that options ask for, is generator output of
   before the option was set, not a hand edit, and is not kept.
5. Pass 3 generates into the package directory with the derived config and the names to keep. The hand-written
   comments of the existing code are then carried onto the regenerated declarations; those that cannot be placed
   are reported as `lost_comments`. Carried are: guard comments (DO NOT, NOTE:, breaking change, Tutone, ...) and
   `Deprecated:` notices, which keep a paragraph of their own so Go tools still see them; lines added by hand
   below a description, also when the schema rewords that description (a line like none of the generated ones
   follows lines like them); comments set apart from a declaration by a blank line, which the generator never
   writes; and notes added below the `Code generated` header of a file.

An operation of the package that the schema has but cannot resolve the types of, while the package already has
its method, is kept as it is, with a warning, and is listed in `kept` with the reason `not in the schema the
generation key sees`. A new operation that cannot be resolved is an error.

### One endpoint name under several paths

When two or more endpoints of a package would get the same method name (`destinations` under
`[actor, account, aiNotifications]` and `[actor, organization, aiNotifications]`), each one without a
`method_name` is named, an explicit `method_name` always winning:

1. From the existing code. The existing `Get*` method whose GraphQL document starts with the endpoint's path and
   name (`actor.organization.aiNotifications.destinations`) gives its name, its `WithContext` variant's name (read from
   the call the method makes) and its query constant's name. `GetDestinationsOrganization`,
   `GetDestinationsWithContextOrganization` and `getDestinationsQueryOrganization` are taken as they are.
2. Otherwise, if the name is still shared with another endpoint of the package: `Get` + the endpoint name capitalised +
   the path elements that differ between the colliding endpoints, capitalised, in order. `channels` under the organization
   path next to `channels` under the account path is `GetChannelsOrganization`. Its `WithContext` variant is the default
   (`GetChannelsOrganizationWithContext`). Endpoints on one path twice cannot be told apart and stay the error.

This applies in every run, derived or not. A template that writes `Get{{.Name | title}}` whatever the config says is
followed: after rendering, the methods, their `WithContext` variants and query constants are given their names, found by
the response type each one decodes into (named after the method, so one per endpoint). The derivation is listed under
`derived.method_names` of the report.

### Positional struct literals

Hand-written code of the package (tests included, generated files not) that builds a generated struct without field names,
`[]EdgeCreateTraceObserverInput{{true, name, region}}`, breaks when the schema adds or drops a field of it. When the
generated struct has other fields than the existing one, the existing declaration is kept as it is, listed in `kept`
with the reason `positional struct literal at <file>:<line>` for each literal.

### Operations that cannot be generated

`tutone generate` exits non-zero, naming the package, each operation and the cause, when an endpoint or mutation that is not
kept cannot be generated: its path is not in the schema, or a type it needs is not, or a new package names a field or mutation the
schema does not have. Nothing is written for the package then. An operation the package already has a method for, whose
types or path the schema cannot resolve, stays kept with a warning. In a package that has code, a name the schema has no field
or mutation for at all is a warning only.

### Existing method signatures

Engineers change generated methods by hand: they drop arguments, make a parameter a pointer, rename it.
Regenerating must not undo that, and must not give an existing method the arguments the schema has gained
since, which would break its callers and can name an input type the package never declared.

So when the file already has a method, its parameter list is kept. `DeriveOperationOverlay` compares the
existing `<pkg>_api.go` with the freshly generated one and, for each method (and its `WithContext` variant)
that both have, finds the mutation or endpoint it belongs to and fills in:

- `exclude_arguments` for each schema argument the existing method does not take,
- `argument_go_types` for each parameter whose Go type differs (e.g. `cursor: "*string"`),
- `rename_arguments` for each parameter whose name differs.

Parameters are matched in order, by name and type. A method whose parameters cannot be matched this way
(more parameters than the schema has, a different order, or a dropped argument the endpoint's path needs) is
reported and left as generated. The result is applied under the explicit config, which wins for any key it
sets. An argument that is only in the explicit config is not touched.

A signature that should change on purpose is a deliberate edit: set `update_existing: true` on that mutation
or endpoint and the existing method no longer fixes its parameters, so the schema and the explicit options
decide. The method, its `WithContext` variant and the constant holding its GraphQL document are then all
generated again, so the document declares every variable the method sends; nothing of the operation is kept as
a hand edit, including a hand-shaped document. Callers of the method have to change with it (client-go's own
tests and Terraform among them), so for new arguments prefer `additional_arguments_method` below.
A new method, which the file does not have yet, always takes the schema's signature. Together with
`keep_existing` it has no effect (the method is not generated), and loading the config logs a warning.

The types of the arguments of every configured endpoint are generated, as they are for a mutation, except an
argument listed in `exclude_arguments`. A signature that does change therefore never names a type the package
does not declare.

### New arguments on an existing method

When the schema adds arguments to an operation the client already has, changing the method breaks its callers.
Set `additional_arguments_method: true` on the mutation or endpoint instead. The existing method, its `WithContext`
variant and its document stay exactly as they are, and Tutone also generates

- `<Method>WithAdditionalArguments` and `<Method>WithAdditionalArgumentsWithContext`, taking every argument of the
  schema: a required argument as a value, an optional one as a pointer (a slice for a list) that is left out of the
  request when unset, as with `include_optional_arguments`;
- a document of its own (`<Method>WithAdditionalArgumentsMutation`, or `get<Method>WithAdditionalArgumentsQuery`), and the
  same return type. A mutation's document returns the result under an alias of the method's name, so the response
  type decodes it.

`<Method>` is the Go name of the method the package has, including a `method_name` such as `GetDestinationsAccount`.
This is the shape client-go already has by hand in `GetManagedAccountsWithAdditionalArguments`. `exclude_arguments`,
`rename_arguments` and `argument_go_types` of the entry apply to the new method; what is derived from the existing
method does not, so the new method does not lose the new arguments.

The key does nothing, with a warning, for an operation the package has no method for yet (the normal method is
generated), and together with `update_existing` or `keep_existing`.

A `<Method>WithAdditionalArguments` that a Tutone-generated file declares (one marked
`Code generated ... DO NOT EDIT`, such as `<package>_api.go` from an earlier run) is generator output, so it is
generated again from the schema on every run, exactly like a new one: when the schema gains more arguments later, the
method, its `WithContext` variant and its document take them, and an optional one is still left out of the request
when unset. The review does not report these declarations as changed existing code or keep them as hand edits; the
base method and every other existing declaration are reviewed as before, and the base method never changes. A
`<Method>WithAdditionalArguments` declared in a hand-written file (no generated marker, such as client-go's
`GetManagedAccountsWithAdditionalArguments` in `accountmanagement_api_.go`) is kept as it is and nothing is generated
for it, so no name is declared twice and the arguments the schema adds later are not in it. In the `--report` the
entry of `derived.additional_arguments_methods` has `"regenerated": true` for a method that was generated again. The
package must derive from its existing code (`derive_from_existing`, the default), or the existing method is
regenerated with the new arguments too.

### Deprecated operations

A mutation or query endpoint that the schema marks `@deprecated` gets a paragraph of its own at the end of the doc
comment of its method (and of its `WithContext` variant): `// Deprecated: <the schema's reason>`, so that Go tools
and linters report its use. Only a method the package does not have yet gets it; the comment of an existing method
is left as it is.

### Review of hand edits: `generate --report`

`tutone generate --report <file>` writes a JSON report of what the run did to the code that was already there.
The report has one entry for each package generated, by package name:

```json
{
  "dashboards": {
    "derived": { },
    "kept": ["Dashboards.DashboardCreateWithContext", "getQuery"],
    "kept_reasons": { "getQuery": ["query.actor.name: alias who"] },
    "changed_existing": [
      { "name": "Widget.Size", "before": "int `json:\"size\"`", "after": "int64 `json:\"size\"`" }
    ]
  }
}
```

- `derived` is what was derived from the existing code to configure the generation. It is free-form JSON and
  left out when nothing was derived.
- `kept` names the declarations that exist both before and after and that the generator cannot reproduce from
  the schema, so a regeneration must keep them as they are. A name is a function, type, const or var by its
  name, or a method as `Receiver.Method`, which is what the `MergeHandWritten` keep list takes (a plain name
  there pins everything of that name, including every method of a type of that name; `Receiver.Method` pins
  that one method). A declaration is listed when
  - it is a function or method whose body differs from the generated one outside its GraphQL document, or
  - it is a GraphQL document (a `query`, `mutation` or `subscription` in a string const or var, or inline in a
    body) with an alias, a named fragment or fragment spread, a directive, an operation variable, or a field
    argument that the generated document does not have, or a variable that is non-null (`Int!`, `[ID!]!`)
    where the generated document has it nullable: the existing document is stricter than the schema, which is
    a hand edit. The schema making a variable required, the reverse, is not. A selection set that leaves out a
    field a struct of the existing package already declares, next to every field the selection does select, is
    a hand edit too: the field was known when the document was written, and left out of it (a field no struct
    has yet is one the schema added since, and the generated document selects it). Promoting the operation again
    with `update_existing` writes the full selection.
  - an operation of the package that the schema has but does not have the types of (the generation key sees a
    smaller schema than the code was made from), when the package already has its method: the method, its
    `WithContext` variant and the constant with its document. This is a warning, not an error, and the reason
    is `not in the schema the generation key sees`. An operation the package does not have yet, and the
    schema cannot resolve, is still an error.

  Documents are compared by structure, not by text. A field added to or removed from a selection set (other
  than a field left out that the package's types declare, above), an
  inline fragment for an implementation the schema added or dropped, a description or comment, formatting,
  whether the schema made a variable required, and anything the generated document has that the existing one lacks, are the
  schema or the generator's settings moving, and are not reported. In a body, these are not differences either:
  - a parameter passed on in the request variables or in the call to the `...WithContext` method, and the
    path a method returns from the response, which follow from the signature and the response type;
  - an `if ... { delete(vars, "name") }` statement the generated body has and the existing one lacks (the other
    way round is a difference, the existing body leaves a variable out that the generator does not);
  - a `case` clause of a `switch` that only one of the two bodies has, as in the generated `UnmarshalJSON` and
    `Unmarshal<Name>Interface`, whose clauses follow the schema. A clause both have must be equal, and so must
    the `default`.

  Run on the output of a generation that was not told to keep them. In a run that already keeps a declaration
  the existing and the generated text are the same, and it is not listed.
- `kept_reasons` says why, for each name in `kept`.
- `carried_comments` (`where`, `text`) and `lost_comments` (`where`, `text`, `reason`) are the hand-written
  comments of the existing code (see pass 3 above) that were put on the regenerated declarations and those that
  could not be. Both are always
  arrays. A declaration that is kept whole keeps its comments, so none of them is lost.
- `changed_existing` is the safety net: every exported declaration the existing code has whose signature, struct
  field type or `json` tag is different in the generated code, or is no longer declared (`after` is empty).
  `name` is a type, function, const or var, `Receiver.Method`, `Type.Field` or, for the members of an enum's
  `<Name>Types` variable, `Var.Member`. Parameter names are not compared, and nor is the order of the fields.
  A field or member the schema added is not a change.
- `accepted_changes` lists, in the same form as `changed_existing` (`name`, `before`, `after`), the changes the
  package accepted with `accept_type_changes`, see "Accepting schema type changes". It is always an array.

Test files are not read. A package directory that does not exist yet has nothing to compare.

### Fields and values the schema dropped

Regenerating a types file drops a struct field or enum value that the schema no longer lists, and code that
uses it stops compiling. With `keep_removed_fields: true` on the package, regenerating keeps them instead:

- A struct field the existing declaration has and the generated one lacks is copied from the existing file as
  it is written there (Go name, type, tags, comments). It is matched to the schema by the name in its `json`
  tag, so a field the schema still lists is never added a second time, and one whose Go type changed is
  generated as the schema says.
- An enum value the existing `<Name>Types` variable has and the generated one lacks is kept in the variable's
  struct type and in its literal.
- Each kept field or value gets a paragraph at the end of its doc comment:
  `// Not in the NerdGraph schema; kept so existing code compiles.` It is not marked `Deprecated:`, because the
  field may be one the schema hides from the key that generated it rather than one it removed.
- Kept members are placed where the generator would have sorted them: by Go name, among the generated ones. The
  same input always gives the same file.

Only types that the existing file and the generated source both declare are looked at, so nothing is added that
the existing file lacks. A field listed in the type's `skip_fields` is left out on purpose and is not kept. A field
is also not kept, with a warning, when the generated struct already uses its Go name for another JSON name, and
fields without a `json` name, embedded fields and fields declared together (`A, B int`) are never kept. A type
set to `keep_existing: true` or marked `DO NOT REGENERATE` is already kept as written.

A struct that gets a generated `UnmarshalJSON` (see "`UnmarshalJSON` for interface and union fields" below)
decodes the fields the schema lists, so that method does not decode a kept field, which stays in the struct. The
queries tutone generates never select a field the schema lacks, so their responses do not carry one. A
hand-written query that selects a kept field into such a struct does not have it decoded.

The option applies to the types file (`typegen`), not to the structs the client file declares for responses. It
needs `preserve_hand_written` to be true, as it is by default; loading the config logs a warning otherwise.
Whatever the existing file declares that the schema dropped as a whole type is kept by the rules above, with or
without this option. With this option such a type is marked too: when its doc comment starts with the form
tutone writes, `// <Name> - <description>` (for an interface type `<Name>Interface`, the name without the suffix),
the same note follows it as its own paragraph, after an empty `//` line, and the type is listed in the log line of
what was kept. A declaration written by hand (another doc form, or none), one marked `DO NOT DELETE` or
`DO NOT REGENERATE`, and one set to `keep_existing: true` are left as they are.

### Field aliases

GraphQL rejects a selection in which two implementations of an interface (or members of a union) declare a field
of the same name with different types, nullability and list-ness included: `managedEntityType` is nullable on one
implementation and non-null on another, so both cannot select it as `managedEntityType`. The field of one of them
has to be selected under an alias, `agentConfigurationManagedEntityType: managedEntityType`, and the struct is
tagged with the alias, since that is the name the response has.

`alias` on a type's field (`types: [{name: ..., fields: [{name: managedEntityType, alias: ...}]}]`) does both for
that field of that type, in every document the package writes that selects it, and in the `json` tag and the key
the decoder of an interface-typed field reads. The alias must be a GraphQL name that is not the name of a field of
the type. Where it comes from, first match wins:

1. The config.
2. The existing code, when the package derives from it: a struct field whose `json` name is not the schema's, but
   an alias that a document of the package selects the field of the same Go name under (`<alias>: <field>`,
   inside the selection of that type when a type condition says so). That is how a hand-made alias survives a
   regeneration, as `alias` in `derived.types`.
3. The generation, for a conflict in a document it writes: it looks at the implementations of each interface or
   union the package's endpoints and mutations select (after `include_implementations`, within
   `max_query_field_depth` and without `exclude_fields`), and for a field that the implementations declare with
   different types, the last implementation to select it keeps the name and each earlier one whose type differs
   gets the alias `<implementation><Field>` in lower camel case. The implementation name is without the words it
   shares at the start with the interface and without an `Entity` suffix:
   `EntityManagementAgentConfigurationEntity.managedEntityType` becomes `agentConfigurationManagedEntityType`. A
   field of a struct the existing code already has, under its own name, is not aliased, since that would change
   the code; the implementations that are new take the alias. The same goes for a type whose response the package
   does not decode into a struct of its own, one that `skip_type_create` leaves to another package
   (`entities.DashboardEntityOutline`): that struct reads the plain name, so its field is not aliased. Only a conflict between fields that are scalars,
   enums, lists or objects of different shape is found. What two objects of the same shape select inside is not.

A document of the existing code that selects the aliased field is no longer kept as a hand edit for it, since the
generator writes the same alias.

### Accepting schema type changes

A regeneration that derives from the existing code keeps a hand edit of a field (its pointer, `omitempty`,
`go_type`, ...) and refuses a change the schema made to it, because it changes what code that uses the type
compiles against. The change is reported as `changed_existing`, and a package whose `changed_existing` is not
empty cannot be updated.

With `accept_type_changes: true` on the package, an existing type whose schema shape changed is generated from
the schema for the fields that changed, pointer and `omitempty` included, and the rest of the type keeps what was
derived (pointer, `omitempty`, `go_type`, `go_name`, `alias`):

- a field that changed between a list and a single value;
- a field whose builtin scalar type changed family (string, number, bool) or whose struct, enum or scalar type
  of the generated types changed to another one. Another number type, a type of the package's own or from
  another package, a builtin where the schema has a named type, and a pointer are hand edits and stay.

A field the schema dropped is not one of them: `keep_removed_fields` decides whether it is kept, with or without
this key, so accepting the type change of one field does not remove other fields that code may use.

The changes are listed in the report as `accepted_changes`, each as `Type.Field` with the `before` and `after`
of the declaration, and not as `changed_existing`. They break code that uses the fields: the report is what the
update has to tell its reviewers. A change that is not one of these still fails as `changed_existing`. The key
has no effect on a package without existing code, or one that does not derive from it.

The key is meant for one update. Left in `.tutone.yml`, it accepts every later schema change to the package's
types without anyone asking, so remove it once the update is generated; the Jenkins job does that before it
commits.

### Optional arguments

Every argument the generated method takes is declared in its GraphQL query and passed on the field it belongs to,
whether it is a parameter of the endpoint or of a field on the query path (`account(id: $accountID)`), and
whether it is required or not. A parameter the query leaves undeclared would be accepted by the method and ignored
by the request.

An optional (nullable) argument is a plain parameter by default, so a caller with no value passes the zero value of
its type: `""`, `0`, `false`, an empty input object. A query endpoint or path field leaves such an argument out of
the request (`if version == 0 { delete(vars, "version") }`, `reflect.ValueOf(&filter).Elem().IsZero()` for a type
that is not a basic one), so the API applies its own default instead of receiving a cursor `""` or a page size `0`.
An argument that `include_arguments` names is always sent, as it has been, so listing one changes nothing for it. A
list of non-null items, `[T!]`, has always been sent too. A mutation declares every argument in its query, and an
optional one is a plain parameter, so a caller with no value sends the type's zero value (`version: 0`).

Arguments that were ignored before take effect now. A caller that already passes a non-zero value for one, such as
`options` and `query` of `GetEntitySearch`, or the `version` of `GetWorkflow`, now sends it.

**Limit of a plain parameter: a zero value is never sent.** A plain optional parameter cannot say "send `0`,
`false`, `""` or an empty input object on purpose", because that is what unset looks like. An example is
`GetManagedAccounts(isCanceled bool)`: `false` is not sent, and the API, for which an omitted `isCanceled` is not
the same as `false`, answers as it does for no value. The same holds for a `version` of `0`, a page size of `0`, and
an API default of `true` that a caller wants to turn off. Whoever uses these methods, a Terraform resource included,
must not rely on an explicit `false` or `0` reaching the API through a plain optional parameter. There are two
ways to make a zero value reach the API: the operation sets `include_optional_arguments` (below), which makes the
parameter a pointer and is a breaking signature change for a method that exists, or the argument is listed in
`include_arguments`, which always sends it, whatever the value, as it did before this change. A zero-value input
object that `reflect` finds all zero (a struct of `false` booleans only) counts as unset as well.

`include_optional_arguments: true` on an endpoint or a mutation changes the parameters for the operation:

- The method takes each nullable argument, of the endpoint and of the path fields, as a pointer, `*T`, so `nil`
  means unset. A list stays `[]T`, which is `nil` when unset. Required arguments and an `accountId` argument shared
  with the path are as they were. A type from `argument_go_types` is used as written and is never made a pointer
  to a pointer. A `field_type_override` that is a pointer already, such as `*Filter`, stays as it is.
- The request's variables leave out a parameter that is `nil`: the generated method deletes its key from `vars`
  right after the map is built (`if first == nil { delete(vars, "first") }`), so the API applies its own default
  (55 optional arguments in the schema have one, e.g. `first: 10`) rather than receiving an explicit `null`. The
  check is written for the method and, for a template that has one, its `context.Context` variant, under the names
  `method_name` and `context_method_name` give them. If the template prints neither, generation logs a warning
  that unset arguments are sent as `null`. A parameter whose `argument_go_types` entry cannot be `nil` (such as
  `string`) is always sent.

The key changes the parameter types of a method that exists, which breaks its callers, so set it on the
operations a package is adding. Operations without it keep their parameter types.

### Narrowed interfaces

`include_implementations` on a `types` entry narrows an interface to some of its implementations, so the
`Unmarshal<Name>Interface` function lists only those in its `switch`. The API still sends the others, and the
function used to end by returning `interface <Name> was not matched against all PossibleTypes`, which fails a
call that may already have taken effect. For a narrowed interface the function now ends by decoding the response
into the `<Name>` struct, which holds the fields every implementation shares, and returning it as
`<Name>Interface`, as the cases of the `switch` return theirs. Only the end of the function changes; the branch
for a response with no `__typename` still returns its error. If the file does not declare both
`type <Name> struct` and `func (x *<Name>) Implements<Name>()`, for example because the type is skipped, the
function is left as it was. An interface that is not narrowed is not touched. A narrowing set only on an endpoint
(`include_implementations` there) does not do this; set it on the type.

### Unions

A GraphQL union is generated the way an interface is: a Go interface `<Name>Interface` with the marker method
`Implements<Name>()`, an `Unmarshal<Name>Interface` function that picks the member by `__typename`, and the
marker method on each member type. A union has no fields, so no `<Name>` struct is made. A field of a union
type has the Go type `<Name>Interface` (`[]<Name>Interface` for a list), and its struct gets an `UnmarshalJSON`.
A query that selects such a field asks for `__typename` and, in an inline fragment per member, each member's
fields. Members are expanded with the union. A member the package does not generate (`skip_type_create`) is
left out of the union with a warning.

Nothing is generated for a union whose Go type the package already has, and its fields keep that type. The
package has it when

- the union is set to `field_type_override` or `skip_type_create`, or
- a hand-written file in the package directory (not a test, and not marked `Code generated ... DO NOT EDIT`)
  declares a type called `<Name>` or, failing that, `<Name>Interface`.

A package with only `<Name>Interface` gets that type for the fields of the union and for what the methods return,
as with a generated union: tutone sets the union's `field_type_override` to it. No generated function decodes
those fields by `__typename`, and `encoding/json` cannot decode into an interface, so the package declares the
`UnmarshalJSON` of the structs that hold them. Tutone leaves a hand-written `UnmarshalJSON` alone (see below).

The members of such a union are not expanded because of it. The response struct of a query endpoint that returns
a type the package supplies, a union or any other, has the endpoint's field, which the method reads.

### `UnmarshalJSON` for interface and union fields

A struct with a field of an interface or union type gets an `UnmarshalJSON` that decodes the field by
`__typename`, for a single value and for a list. That includes the structs on the way to a query endpoint
(for example `EntityManagementActorStitchedFields`, whose `entity` is a single interface value), and the
`<Name>QueryResponse` struct of a mutation that sends no variables and returns an interface or a union, as long
as the package generates the `Unmarshal<Name>Interface` function for every interface field of the struct. When
the package supplies the Go type of an interface by hand there is no such function, and the struct gets no
`UnmarshalJSON`.

The `<Name>QueryResponse` struct of a mutation that sends variables is declared by the client template, which
has no `UnmarshalJSON`. Such a mutation does not decode a result that is an interface or a union: the call fails
with `json: cannot unmarshal object into Go struct field ...`. The package declares `UnmarshalJSON` for that
struct in a hand-written file.

It is also not generated when a hand-written file of the package, as described above, already declares
`UnmarshalJSON` on that type, so the package never declares it twice. An `UnmarshalJSON` in the file being
generated follows the rules for hand-written code above.

### Package and client type names

`go_package_name` and `client_type_name` apply whatever the template writes. After a template is rendered,
tutone sets the `package` line of the file to `go_package_name`, and, in `nerdgraphclient` output, gives the
methods whose receiver is the default client type (the package name with its first letter upper-cased, which is
what a template's `title` produces) the type `client_type_name`. Templates written before these keys existed
(`package {{.PackageName | lower}}` and `{{$packageName | title}}` as the receiver) therefore need no change. Only
receivers are renamed. A key that is not set leaves what the template wrote as it is.

### Optional nested inputs

Go's `encoding/json` never omits a struct value, whatever its tag says, so an optional nested input generated
as a value, such as `Link DashboardWidgetLinkInput` with `json:"link,omitempty"`, is always sent, as
`"link":{"url":""}` when the caller sets nothing, and an API that validates the object rejects the request.
With `optional_input_pointers` on, which is the default, a field is generated as a pointer, `Link *DashboardWidgetLinkInput`,
when all of these hold:

- the field belongs to an INPUT_OBJECT type,
- its GraphQL type is nullable (not `NON_NULL`),
- it is not a list, and
- its type is an INPUT_OBJECT.

A required nested input, a list, a scalar or enum, and anything on an output type are left as they are. The
tag keeps `omitempty`, which now omits a nil pointer. A field's own `pointer: false` keeps it a value, and a
`go_type` replaces the type entirely. Set `optional_input_pointers: false` to turn the rule off for a package.

The rule changes the type of a field that is a value today: callers that set it must take the address. When the
types file the package regenerates already declares the field, the shape it has there is kept, so an existing
field is not changed by this option.

### Optional scalar inputs

A nullable boolean or number of an input type that is generated as a value with `omitempty`, `Active bool` with
`json:"active,omitempty"`, can never send `false` or `0`: the encoder leaves them out. With `optional_scalar_pointers`
on, a field is generated as a pointer (`Active *bool`, `Height *int`, `Ttl *float64`) when all of these hold:

- the field belongs to an INPUT_OBJECT type and its GraphQL type is nullable,
- its json tag has `omitempty`,
- it is a Boolean, an Int, a Float, or a custom scalar that the package creates as a Go number or bool (`create_as`)
  or overrides with one (`field_type_override`), and not an ID, a string, an enum or a type from another package, or
- it is a list of scalars of any kind, which is then a pointer to the slice (`ExcludeResourceTypes *[]string`),
  so an empty list is sent as `[]`.

A field's own `pointer: false`, `omitempty: false` or `go_type` wins. The default is on only for a generation that
keeps the shape of the fields the package already has: a field the existing types file declares keeps the shape it
has there (it is derived as a `go_type`), so only a field that is new gets the pointer. Set the option to `true` or
`false` to decide for a package, whether or not it derives from its existing code.

### Types nothing reaches

The types of a package are expanded from every type that has a field named like a configured endpoint, wherever in
the schema that type is, and from the whole of each type a method returns, so a generation can write a type, with
the types it uses, that no method, argument, response or other type of the package refers to. An exported type that
the generation wrote, that the existing code did not declare, that the package's `types:` entries do not name and
that nothing in the package reaches is removed again, with its methods, its enum table, its `Unmarshal<Type>Interface`
function and the imports only it needed. A use in a hand-written file, a test file or a kept declaration reaches a
type. A type the existing code declares is never removed. The names are in `dropped_unreachable_types` of the report.

### Other generation rules

- Structs with the same name that arise from different query paths are merged into one. Two fields of the
  same name must have the same type, otherwise generation fails and names the field.
- Structs that contain each other by value (an invalid recursive type in Go) get a pointer on one field.
  A `pointer: true` field override takes effect first.
- Generation fails if two methods in a package would get the same Go name, or if two parameters of one method
  would.
- A mutation or query endpoint whose type is a scalar or an enum, or a list of them, is queried without a
  selection set.
- A mutation whose Go return type is not an exported identifier, such as `bool`, `[]string` or
  `nrtime.EpochSeconds`, returns that type, read from the `Result` field of its `<Name>QueryResponse` struct. The
  client template can only print a type that is an identifier, so tutone renders the method with a stand-in and
  puts the type back.
- A mutation that sends no variables is queried without parentheses (`mutation { name { ... } }`), and its
  `<Name>QueryResponse` struct is declared in the types file, because the client template declares that struct
  only for a mutation with variables. A package without the `nerdgraphclient` generator gets none.
- An endpoint below `account(id:)` that has an `accountId` argument of the same type as the account takes one
  `accountID` parameter and sends it for both. When the types differ, generation fails and names the parameter;
  `exclude_arguments` resolves it.
- Generating `agentApplications_api.go` when `agentapplications_api.go` exists writes to
  `agentapplications_api.go` and logs a warning naming both; set `file_name` so they agree.
