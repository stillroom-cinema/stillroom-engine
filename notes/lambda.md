#### To create lambda by zipping the code use this command

```bash
(eval "$(terraform -chdir=infra output -raw lambda_wif_cred_config_command)" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -tags lambda.norpc -o build/bootstrap ./cmd/dispatcher && zip -j build/dispatcher.zip build/bootstrap build/gcp-wif-config.json && unzip -l build/dispatcher.zip)
```
