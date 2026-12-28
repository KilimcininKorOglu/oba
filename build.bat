@echo off
setlocal enabledelayedexpansion

set BINARY_NAME=oba
set BUILD_DIR=bin
set CMD_DIR=cmd\oba
set DOCKER_IMAGE=oba:latest
set GOLANGCI_LINT=github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0

:: Get version info
for /f "tokens=*" %%i in ('git describe --tags --always --dirty 2^>nul') do set VERSION=%%i
if not defined VERSION set VERSION=1.0.0

for /f "tokens=*" %%i in ('git rev-parse --short HEAD 2^>nul') do set COMMIT=%%i
if not defined COMMIT set COMMIT=unknown

for /f "tokens=*" %%i in ('powershell -command "Get-Date -Format 'yyyy-MM-ddTHH:mm:ssZ' -AsUTC"') do set BUILD_DATE=%%i
if not defined BUILD_DATE set BUILD_DATE=unknown

set LDFLAGS=-s -w -X 'main.version=%VERSION%' -X 'main.commit=%COMMIT%' -X 'main.buildDate=%BUILD_DATE%'

if "%~1"=="" goto help
goto %~1

:build
    if not exist %BUILD_DIR% mkdir %BUILD_DIR%
    go build -ldflags "%LDFLAGS%" -o %BUILD_DIR%\%BINARY_NAME%.exe .\%CMD_DIR%
    goto end

:clean
    if exist %BUILD_DIR% rmdir /s /q %BUILD_DIR%
    go clean
    goto end

:test
    go test ./...
    goto end

:test-race
    go test -race -timeout 30m ./...
    goto end

:test-cover
    go test -cover ./...
    goto end

:test-verbose
    go test -v ./...
    goto end

:bench
    go test -bench=. -benchmem ./...
    goto end

:run
    call :build
    %BUILD_DIR%\%BINARY_NAME%.exe serve
    goto end

:fmt
    go fmt ./...
    goto end

:vet
    go vet ./...
    goto end

:lint
    call :fmt
    call :vet
    go run %GOLANGCI_LINT% run ./...
    goto end

:docker
    docker build --build-arg VERSION=%VERSION% --build-arg COMMIT=%COMMIT% --build-arg BUILD_DATE=%BUILD_DATE% -t %DOCKER_IMAGE% .
    goto end

:docker-run
    docker run -d --name oba-server -p 1389:1389 -p 8080:8080 -v %cd%\docker-data:/var/lib/oba %DOCKER_IMAGE% ./bin/oba serve --config /var/lib/oba/config.yaml
    goto end

:docker-stop
    docker rm -f oba-server 2>nul
    goto end

:docker-logs
    docker logs -f oba-server
    goto end

:up
    set VERSION=%VERSION%& set COMMIT=%COMMIT%& set BUILD_DATE=%BUILD_DATE%& docker compose up -d --build
    goto end

:down
    docker compose down
    goto end

:restart
    docker compose restart
    goto end

:logs
    docker compose logs -f oba
    goto end

:up-cluster
    set VERSION=%VERSION%& set COMMIT=%COMMIT%& set BUILD_DATE=%BUILD_DATE%& docker compose -f docker-compose.cluster.yml up -d --build
    goto end

:down-cluster
    docker compose -f docker-compose.cluster.yml down
    goto end

:restart-cluster
    docker compose -f docker-compose.cluster.yml restart
    goto end

:logs-cluster
    docker compose -f docker-compose.cluster.yml logs -f
    goto end

:clean-cluster-data
    for %%d in (docker-cluster\node1 docker-cluster\node2 docker-cluster\node3) do (
        for %%s in (data log raft) do if exist %%d\%%s rmdir /s /q %%d\%%s
        if exist %%d\oba.pid del /q %%d\oba.pid
    )
    goto end

:verify-cluster
    scripts\verify_cluster.sh
    goto end

:help
    echo Available commands:
    echo   build           - Build the binary to bin\
    echo   clean           - Remove build artifacts
    echo   test            - Run all tests
    echo   test-race       - Run tests with race detector
    echo   test-cover      - Run tests with coverage
    echo   test-verbose    - Run tests with verbose output
    echo   bench           - Run benchmarks
    echo   run             - Build and run the server
    echo   fmt             - Format code
    echo   vet             - Run go vet
    echo   lint            - Run fmt, vet and golangci-lint
    echo   docker          - Build Docker image
    echo   docker-run      - Run server in Docker container
    echo   docker-stop     - Stop Docker container
    echo   docker-logs     - View Docker container logs
    echo   up              - Build and start all services (docker compose)
    echo   down            - Stop all services (docker compose)
    echo   restart         - Restart all services (docker compose)
    echo   logs            - View server logs (docker compose)
    echo   up-cluster      - Build and start cluster services
    echo   down-cluster    - Stop cluster services
    echo   restart-cluster - Restart cluster services
    echo   logs-cluster    - View cluster service logs
    echo   clean-cluster-data - Remove the data and logs of the stopped cluster, keep its certificates
    echo   verify-cluster  - Check the running cluster, also with killed servers and a cut network
    goto end

:end
    endlocal
