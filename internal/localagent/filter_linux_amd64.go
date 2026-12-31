package localagent

import "ataniq/internal/leadsandbox/seccompfilter"

func filterBytes() ([]byte, error) { return seccompfilter.Bytes() }
