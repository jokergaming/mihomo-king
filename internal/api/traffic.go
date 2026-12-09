package api

import "errors"

type TrafficTotals struct {
	Upload   uint64
	Download uint64
}

type Traffic struct {
	Upload   uint64
	Download uint64
	Totals   TrafficTotals
}

// Traffic reads one frame from Mihomo's traffic stream. Older releases
// provide rates only, so read the connection counters when totals are absent.
func (c *Client) Traffic() (Traffic, error) {
	var frame struct {
		Up        *uint64 `json:"up"`
		Down      *uint64 `json:"down"`
		UpTotal   *uint64 `json:"upTotal"`
		DownTotal *uint64 `json:"downTotal"`
	}
	if err := c.get("/traffic", &frame); err != nil {
		return Traffic{}, err
	}
	if frame.Up == nil || frame.Down == nil {
		return Traffic{}, errors.New("controller omitted traffic rates")
	}
	result := Traffic{Upload: *frame.Up, Download: *frame.Down}
	if frame.UpTotal != nil && frame.DownTotal != nil {
		result.Totals = TrafficTotals{Upload: *frame.UpTotal, Download: *frame.DownTotal}
		return result, nil
	}
	totals, err := c.ConnectionTotals()
	result.Totals = totals
	return result, err
}

// ConnectionTotals reads the process-wide counters exposed by the Clash API.
func (c *Client) ConnectionTotals() (TrafficTotals, error) {
	var snapshot struct {
		Upload   *uint64 `json:"uploadTotal"`
		Download *uint64 `json:"downloadTotal"`
	}
	if err := c.get("/connections", &snapshot); err != nil {
		return TrafficTotals{}, err
	}
	if snapshot.Upload == nil || snapshot.Download == nil {
		return TrafficTotals{}, errors.New("controller omitted traffic totals")
	}
	return TrafficTotals{Upload: *snapshot.Upload, Download: *snapshot.Download}, nil
}
