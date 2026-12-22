package worker

// ignoredEnv are the old local limit settings. The hub sets the limits now
// (R25), so the worker does not read these.
var ignoredEnv = []string{EnvPaceAhead, EnvCapWeek, EnvCap5h}

// IgnoreLimitSettings returns a getenv that gives an empty text for the old
// local limit settings, and the names of those that are set (not empty), in
// a fixed order. All other names pass through.
func IgnoreLimitSettings(getenv func(string) string) (func(string) string, []string) {
	var set []string
	for _, k := range ignoredEnv {
		if getenv(k) != "" {
			set = append(set, k)
		}
	}
	return func(k string) string {
		for _, i := range ignoredEnv {
			if k == i {
				return ""
			}
		}
		return getenv(k)
	}, set
}
