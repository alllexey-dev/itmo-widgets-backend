// Package wire holds every type Backend exchanges with clients: response bodies, request bodies and push payloads,
// one file per Kotlin feature the type comes from (docs/go-rewrite/features.md, "Shared wire types"). Feature
// packages import wire and ports, never each other; after wave 0 only the origin feature's unit edits its file.
//
// The types are copies of the Kotlin `web` models, and the golden fixtures of src/test/resources/contract prove
// them: every fixture is read into its type with unknown keys refused, written again and compared.
//
// Conventions (the codec is internal/platform/jsonx; nothing here encodes JSON on its own):
//
//   - The Go type has the Kotlin class name; a nested class Outer.Inner is OuterInner. Fields are declared in the
//     Kotlin constructor order with the Kotlin property name in the `json` tag, `is` prefixes included.
//   - Kotlin Int is int, Long is int64, Boolean is bool, String is string, UUID is uuid.UUID,
//     Instant is jsonx.Instant, OffsetDateTime is jsonx.OffsetDateTime, LocalDate is jsonx.LocalDate,
//     LocalTime is jsonx.LocalTime, JsonNode is json.RawMessage, List<T> is []T, Map<String, T> is map[string]T.
//   - A nullable Kotlin type is a pointer: String? is *string, List<T>? is *[]T. Nothing else is a pointer, so a
//     non-pointer field can never be written as null, and null is refused when it is read.
//   - No `omitempty`. Nulls are written; a nil slice is written as []. The one exception is a property with
//     @JsonInclude(NON_NULL), tagged `jsonx:"omitnull"`.
//   - An enum is a string type with one constant per Kotlin constant, named <Type><Constant>, whose value is the
//     wire string (the constant name, or the @JsonValue string), and an EnumValues method listing them all.
//   - A request type tags a non-null reference parameter without a default with `jsonx:"required"` and sets
//     defaults that are not the zero value in SetDefaults (jsonx.Defaulter).
//   - Push payloads and client events are written with jsonx.MarshalOmitNull, HTTP bodies with jsonx.Marshal; the
//     types are the same either way.
package wire
