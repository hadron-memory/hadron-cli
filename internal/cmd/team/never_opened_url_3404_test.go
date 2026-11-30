package team

// hadron-cli#2997/#3404: tests that need "a connection that never opened" — an address the
// dial cannot reach, so the outcome is provably "nothing was sent" — must not get it by
// closing an httptest.Server and reusing its URL: the close frees an ephemeral port any
// process on a busy host can rebind before the CLI dials, and whatever took it answers,
// which is how the same leg in internal/cmd flaked once per full run (cli#3404, the class
// of cli#2997). Port 0 cannot be bound at the URL's own port by anyone, so no listener can
// ever answer there; every way that dial fails is a transport failure the CLI maps to
// "could not reach the server" (exit 7) and a request that was never processed. That
// classification is pinned where it lives: internal/cmd's never_opened_url_2997_test.go
// and internal/api's TestEveryDialFailureIsUnreachableAndNotProcessed_2997; this package
// only needs the address.
const neverOpenedServerURL = "http://127.0.0.1:0"
