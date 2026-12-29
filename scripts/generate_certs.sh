#!/bin/bash
# Creates a development CA plus server and client certificates in certs/.
# Existing files there are replaced.

set -euo pipefail
cd "$(dirname "$0")/.."

# Git Bash on Windows would otherwise turn "/CN=..." into a file path.
export MSYS2_ARG_CONV_EXCL="/CN="

# Create directories for certificates; new files are readable by the owner only
umask 077
mkdir -p certs/{ca,server,client}

# Generate CA private key and certificate
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out certs/ca/ca.key
openssl req -new -x509 -key certs/ca/ca.key -out certs/ca/ca.crt -days 365 -subj "/CN=Kafka Gateway CA"

# Generate server private key and CSR
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out certs/server/server.key
openssl req -new -key certs/server/server.key -out certs/server/server.csr -subj "/CN=localhost"

# Create server certificate config
cat > certs/server/server.conf << EOF
[v3_req]
basicConstraints = CA:FALSE
keyUsage = digitalSignature, keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = @alt_names

[alt_names]
DNS.1 = localhost
IP.1 = 127.0.0.1
IP.2 = ::1
EOF

# Sign server certificate with CA
openssl x509 -req \
    -in certs/server/server.csr \
    -CA certs/ca/ca.crt \
    -CAkey certs/ca/ca.key \
    -CAcreateserial \
    -out certs/server/server.crt \
    -days 365 \
    -extfile certs/server/server.conf \
    -extensions v3_req

# Generate client private key and CSR
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out certs/client/client.key
openssl req -new -key certs/client/client.key -out certs/client/client.csr -subj "/CN=kafka-gateway-client"

# Sign client certificate with CA
cat > certs/client/client.conf << EOF
[v3_req]
basicConstraints = CA:FALSE
keyUsage = digitalSignature
extendedKeyUsage = clientAuth
EOF
openssl x509 -req \
    -in certs/client/client.csr \
    -CA certs/ca/ca.crt \
    -CAkey certs/ca/ca.key \
    -CAcreateserial \
    -out certs/client/client.crt \
    -days 365 \
    -extfile certs/client/client.conf \
    -extensions v3_req

# Package the client certificate for browser import
openssl pkcs12 -export -out certs/client/client.p12 \
    -inkey certs/client/client.key \
    -in certs/client/client.crt \
    -certfile certs/ca/ca.crt \
    -passout pass:changeit

echo "Certificates generated successfully in the certs directory"
