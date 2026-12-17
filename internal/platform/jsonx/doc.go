// Package jsonx is the one JSON codec of Backend. It reproduces what Spring's Jackson mapper writes and accepts, so
// released clients see the same bytes-level conventions (docs/go-rewrite/platform.md, "JSON serialization"). No other
// package encodes or decodes JSON bodies on its own.
//
// Writing ([Marshal]):
//   - a nil pointer or interface is null and is always written; a nil slice is [] and a nil map is {}, never null
//     (a nullable list is a pointer to a slice);
//   - compact output, raw UTF-8, no HTML escaping, no trailing newline;
//   - map keys in name order, except a key type that implements [Enum]: its keys in EnumValues order (Kotlin's
//     enum-keyed maps are built over Enum.entries), unknown keys after them in name order;
//   - struct fields in declaration order, named by the `json` tag; `jsonx:"omitnull"` drops a nil field (Jackson
//     NON_NULL on one property);
//   - [MarshalOmitNull] drops every null object member and map value (the FCM and client-event mapper);
//   - [json.RawMessage] is passed through compacted (a stored jsonb value).
//
// Reading ([Decode], [Unmarshal]):
//   - keys match case-sensitively, a duplicate key takes the last value, unknown keys and content after the value
//     are ignored ([UnmarshalStrict] rejects unknown keys, for fixture tests);
//   - null is accepted only by a pointer, an interface or a numeric or boolean kind (which reads as zero, not as
//     the default); null for anything else fails, as Kotlin non-null references do, and so does a null element of
//     a list of such kinds (Kotlin failed on it with a 500);
//   - an absent key keeps what [Defaulter.SetDefaults] put there, or the zero value; `jsonx:"required"` makes an
//     absent key fail (a Kotlin non-null reference parameter without a default);
//   - a string kind whose type implements [Enum] accepts only its listed values; ordinals are not accepted;
//   - a uuid.UUID (also behind a pointer, in a slice or as a map value) accepts only the canonical form: 36
//     characters, 8-4-4-4-12 hex digits in any case; 32 bare digits, braces and urn:uuid: fail;
//   - scalars coerce the way Jackson's defaults do: "12" and 12.9 read as the int 12, "true" and 1 as true, 12 and
//     true as the strings "12" and "true". [StrictBool] accepts only true and false;
//   - a Go int is a Kotlin Int: a value outside 32 bits fails, as Jackson's does; a Kotlin Long is an int64 field.
//
// Time types: [Instant], [OffsetDateTime], [LocalDate], [LocalTime].
package jsonx
