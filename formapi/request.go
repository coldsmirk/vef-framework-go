package formapi

// Request addresses a backend RPC operation invoked by a form data source or
// action sequence, carrying unevaluated parameter values for both request
// channels (Params and Meta).
//
// Parameters may be literals or bound to live form state, so a request does
// not necessarily resolve identically for every record. Ask HasBoundParams
// before assuming one call can serve an entire table or column.
type Request struct {
	// Resource is the API resource name.
	Resource string `json:"resource"`
	// Action is the operation name on that resource.
	Action string `json:"action"`
	// Version is the resource version (e.g. "v1"). Empty means the default.
	Version string `json:"version,omitempty"`
	// Params are unevaluated values sent in Request.Params (decoded by api.P structs).
	Params map[string]DynamicValue `json:"params,omitempty"`
	// Meta are unevaluated values sent in Request.Meta (decoded by api.M structs
	// and built-in meta types such as page.Pageable).
	Meta map[string]DynamicValue `json:"meta,omitempty"`
}

// HasBoundParams reports whether any parameter in Params or Meta is bound to
// live form or runtime state by reference or expression.
func (r *Request) HasBoundParams() bool {
	if r == nil {
		return false
	}

	return hasBoundValues(r.Params) || hasBoundValues(r.Meta)
}

func hasBoundValues(values map[string]DynamicValue) bool {
	for _, value := range values {
		if value.IsBound() {
			return true
		}
	}

	return false
}
