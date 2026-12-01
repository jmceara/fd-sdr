## FD SDR library. Every build and test run through these targets advances
## the build number in version/build.num (commit it with your change).
## Without make: go run ./internal/dev build|test|race

.PHONY: build test race

build:
	go run ./internal/dev build
test:
	go run ./internal/dev test
race:
	go run ./internal/dev race
