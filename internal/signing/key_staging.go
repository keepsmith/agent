//go:build staging

package signing

import _ "embed"

//go:embed keys/stackforger_staging.asc
var pubKey []byte
