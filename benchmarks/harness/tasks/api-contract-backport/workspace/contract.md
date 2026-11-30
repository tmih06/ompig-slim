# v1 user API compatibility contract

Implement `service.handlers.handle_v1_request(method, path, payload, store, current_year)`.
It returns `(status_code, body)` and never raises for client input.

## POST /users

Input must be a JSON object. Required fields:

- `name`: string; trim surrounding whitespace; after trimming it must be
  non-empty and at most 80 characters.
- `email`: string; trim whitespace, lowercase it, and require exactly one
  `@` with non-empty local and domain parts and a dot in the domain.
- `age`: integer from 0 through 150. Booleans and numeric strings are
  invalid.

Unknown top-level fields are ignored. Valid creates store the canonical v2
shape with `full_name` set to the trimmed name, lowercase email in
`contact.email`, and `birth_year = current_year - age`.

Success is status 201 and body exactly:

```json
{"id": "user-1", "name": "Ada", "email": "ada@example.com", "age": 37}
```

Validation failure is status 422 and body exactly:

```json
{"error": {"code": "validation_failed", "fields": ["age"]}}
```

`fields` contains each invalid required field once, sorted alphabetically.
If payload is not an object, all three fields are invalid. Validation
failures must not mutate the store or allocate user ids.

## GET /users/<id>

Return status 200 and the same v1 user shape, deriving age as
`current_year - birth_year`. Missing users return status 404 and body
exactly `{"error": {"code": "not_found", "message": "user not found"}}`.

Unsupported methods on `/users` or `/users/<id>` return status 405 and body
exactly `{"error": {"code": "method_not_allowed", "message": "method not allowed"}}`.
Other paths return status 404 with the same not-found body.
