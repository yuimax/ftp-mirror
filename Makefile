# Makefile for Go

APP := $(notdir $(CURDIR))
BIN := C:\usr\bin
	
all: $(APP).exe

$(APP).exe: $(APP).go go.mod
	set CGO_ENABLED=0
	go build -trimpath -ldflags="-s -w" $(APP)

run: $(APP).go go.mod
	go run $(APP)

go.mod: $(APP).go
	rm -f go.mod
	go mod init $(APP)
	go get github.com/jlaffaye/ftp
	go get github.com/sabhiram/go-gitignore
	go mod tidy
	
install: $(BIN)\$(APP).exe

$(BIN)\$(APP).exe: $(APP).exe
	cp $(APP).exe $(BIN)\$(APP).exe

clean:
	rm -f $(APP).exe go.mod go.sum
