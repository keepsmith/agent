api_addr = "https://${OPENBAO_DNS_NAME}:8200"
cluster_addr = "https://${EC2_PRIVATE_DNS}:8201"

ui = true
log_level = "${OPENBAO_LOG_LEVEL}"
plugin_directory = "/opt/openbao/plugins"
plugin_auto_download = true
plugin_auto_register = true

storage "raft" {
  node_id = "${EC2_INSTANCE_ID}"
  path = "/opt/openbao/data"
  retry_join {
    auto_join           = "provider=aws region=${AWS_REGION} addr_type=private_v4 tag_key=stackforger:openbao-autojoin tag_value=${STACK_ID_SHORT}"
    leader_ca_cert_file = "/opt/openbao/tls/ca.crt"
  }
}

listener "tcp" {
  address             = "0.0.0.0:8200"
  tls_cert_file       = "/opt/openbao/tls/tls.crt"
  tls_key_file        = "/opt/openbao/tls/tls.key"
}

seal "awskms" {
  region = "${AWS_REGION}"
  kms_key_id = "${KMS_SEAL_KEY_ARN}"
}

plugin "auth" "aws" {
  image       = "ghcr.io/openbao/openbao-plugin-auth-aws"
  version     = "v0.1.1"
  sha256sum   = "7a77057e62973c1aae6035f52110e3302605a47b622756d954915b7b55eca10c"
  binary_name = "openbao-plugin-auth-aws"
}

audit "file" "primary" {
  description = "Primary audit log destination"
  options {
    file_path = "/var/log/openbao/audit.log"
    mode = "0640" // group read for agent to upload
    log_raw = "false"
  }
}

audit "file" "secondary" {
  description = "Secondary audit log destination"
  options {
    file_path = "/var/log/openbao-secondary/audit.log"
    mode = "0640" // group read for agent to upload
    log_raw = "false"
  }
}
