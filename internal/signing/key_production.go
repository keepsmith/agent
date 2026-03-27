//go:build production

package signing

import _ "embed"

//go:embed keys/stackforger_production.asc
var pubKey []byte
