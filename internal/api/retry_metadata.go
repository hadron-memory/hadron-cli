package api

// RetryMetadata is the retry facts the server put on a refusal with this code:
// extensions.retryable and extensions.retryAfterSeconds, as sent, and nothing
// else. Nil when it sent neither. Call it on the RAW error (cli#3671). It is for
// the caller to act on: the CLI never retries because of it.
func RetryMetadata(err error, code string) map[string]any {
	for _, e := range graphQLErrors(err) {
		if e == nil || extensionCode(e) != code {
			continue
		}
		out := map[string]any{}
		if v, ok := e.Extensions["retryable"].(bool); ok {
			out["retryable"] = v
		}
		if v, ok := e.Extensions["retryAfterSeconds"].(float64); ok {
			out["retryAfterSeconds"] = v
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}
