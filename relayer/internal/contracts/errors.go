package contracts

import (
	"errors"
	"regexp"
	"strings"
)

// A sending method (Relay included) ends in one of three ways, which a caller tells apart:
//
//   - an answer: the call landed, succeeded and returned;
//   - a *CallError, errors.Is(err, ErrRefused): the node says it had no effect (a contract that threw, or a
//     transaction the node did not take). On a real node the reason is unknown (plan Decision 36): the node answers
//     status 1 "call to contract failed" and the text of the exception never reaches the API, so Prefix and Message are
//     empty. The word is filled only where the node or the harness gives it, as detail for logs; no rule may need it.
//     A refusal is not final, not to be retried at once, and not an unknown outcome;
//   - errors.Is(err, credits.ErrOutcomeUnknown): it may or may not have landed; read the chain before repeating it.
//
// Any other error: nothing was sent (bad arguments, an unreachable node).

// ErrNoRecord is a getter that has nothing to answer where a value is required.
var ErrNoRecord = errors.New("contracts: the contract holds no such record")

// ErrRefused matches every *CallError.
var ErrRefused = errors.New("contracts: the call was refused")

// CallError is a refused call.
type CallError struct {
	// Prefix is the contract's error word (spec 5.13), "" when the node does not give it.
	Prefix string
	// Message is the contract's "<prefix>: <detail>", "" when the node does not give it.
	Message string
	// Node is the node's status code and message, for logs.
	NodeCode    int32
	NodeMessage string
}

func (e *CallError) Error() string {
	reason := e.Message
	if reason == "" {
		reason = "reason unknown (" + quoted(e.NodeMessage) + ")"
	}
	return "contracts: refused: " + reason
}

// Is makes errors.Is(err, ErrRefused) true.
func (e *CallError) Is(target error) bool { return target == ErrRefused }

// IsPrefix reports a refusal whose contract word is p. On a real node the word is not known (Decision 36), so a false
// answer does not say the word was another one.
func IsPrefix(err error, p string) bool {
	var e *CallError
	return errors.As(err, &e) && e.Prefix == p && p != ""
}

// the words of spec 5.13; "use burnForEvm" is the refusal of burn, which no adapter calls
var prefixes = []string{"paused", "blocked", "not relayer", "version", "mismatch", "amount", "address", "bond", "cap",
	"time", "proof", "limit", "state", "signature", "vote", "done", "stale"}

var thrown = regexp.MustCompile(`(?:^|IllegalStateException: )(` + strings.Join(prefixes, "|") + `): ([^\r\n]*)`)

// maxMessage bounds what of a node's or a contract's text is kept: it is untrusted.
const maxMessage = 200

// refused is the refusal the node reported with code and message.
func refused(code int32, message string) *CallError {
	e := &CallError{NodeCode: code, NodeMessage: clip(message)}
	if m := thrown.FindStringSubmatch(message); m != nil {
		e.Prefix, e.Message = m[1], clip(m[1]+": "+m[2])
	}
	return e
}

func clip(s string) string {
	if len(s) > maxMessage {
		s = s[:maxMessage]
	}
	return s
}

// quoted keeps control characters of an untrusted text out of a log line.
func quoted(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}
