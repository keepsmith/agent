//go:build staging

package signing

import _ "embed"

//go:embed keys/keepsmith_staging.asc
var pubKey []byte
