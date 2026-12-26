.PHONY: test-server build-arm64 build-amd64 build-android

test-server:
	cd ../server && go vet ./... && go test -v ./...

build-arm64:
	cd ../server && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o ../dist/reelay-linux-arm64 ./cmd/reelay

build-amd64:
	cd ../server && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o ../dist/reelay-linux-amd64 ./cmd/reelay

build-android:
	cd ../android && gradle assembleDebug --no-daemon
