package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"

	"github.com/CreditsCommunity/bridge/relayer/internal/links"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// Client is the API of a relayer behind its socket.
type Client struct {
	http   *http.Client
	secret string
}

var _ API = (*Client)(nil)

// maxAnswer bounds what a client reads of one answer.
const maxAnswer = 32 << 20

// Dial reaches the relayer's socket with the secret of secretFile.
func Dial(path, secretFile string) (*Client, error) {
	secret, err := readSecret(secretFile)
	if err != nil {
		return nil, err
	}
	c, err := net.Dial("unix", path)
	if err != nil {
		return nil, fmt.Errorf("control: no relayer answers at %s: %w", path, err)
	}
	c.Close()
	return &Client{secret: secret, http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		}}}}, nil
}

func (c *Client) call(ctx context.Context, method, route string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("control: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://relayer/v1/"+route, body)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	req.Header.Set("Authorization", bearer+c.secret)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("control: the relayer did not answer (it refuses another user): %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return errors.New("control: the relayer refuses the secret")
	default:
		var e errorAnswer
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			return fmt.Errorf("control: the relayer answered %s", resp.Status)
		}
		return errors.New(e.Error)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("control: an answer that cannot be read: %w", err)
	}
	return nil
}

// Status implements API.
func (c *Client) Status(ctx context.Context) (out Status, err error) {
	err = c.call(ctx, http.MethodGet, "status", nil, &out)
	return out, err
}

// Pending implements API.
func (c *Client) Pending(ctx context.Context) (out Pending, err error) {
	err = c.call(ctx, http.MethodGet, "pending", nil, &out)
	return out, err
}

// Alignment implements API.
func (c *Client) Alignment(ctx context.Context) (out []loops.Alignment, err error) {
	err = c.call(ctx, http.MethodGet, "alignment", nil, &out)
	return out, err
}

// Incidents implements API.
func (c *Client) Incidents(ctx context.Context) (out []loops.Incident, err error) {
	err = c.call(ctx, http.MethodGet, "incidents", nil, &out)
	return out, err
}

// Links implements API.
func (c *Client) Links(ctx context.Context, target string) (out links.Report, err error) {
	err = c.call(ctx, http.MethodGet, "links?target="+url.QueryEscape(target), nil, &out)
	return out, err
}

// Prepare implements API.
func (c *Client) Prepare(ctx context.Context, op Op) (out Plan, err error) {
	err = c.call(ctx, http.MethodPost, "prepare", prepareRequest{op}, &out)
	return out, err
}

// Execute implements API.
func (c *Client) Execute(ctx context.Context, planID string, walletSig []byte) (out Result, err error) {
	err = c.call(ctx, http.MethodPost, "execute", executeRequest{planID, walletSig}, &out)
	return out, err
}
