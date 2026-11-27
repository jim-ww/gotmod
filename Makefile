# make            build the DLLs and dist/gotmod-first-person.zip
# make dll        build build/version.dll and build/gotmod-fp.dll only
# make clean

FP := mods/first-person
ZIP := dist/gotmod-first-person.zip
DLLS := build/version.dll build/gotmod-fp.dll

all: $(ZIP)

dll: $(DLLS)

$(DLLS) &: $(wildcard hook/*.go hook/*.c hook/native/*.c hook/native/*.h sig/*.go) hook/build.sh go.mod go.sum
	hook/build.sh

$(ZIP): $(DLLS) $(FP)/gotmod-probe.go $(FP)/gotmod-fp.ini release/README.txt LICENSE cmd/mkzip/main.go
	mkdir -p dist
	go run ./cmd/mkzip $@ $(DLLS) $(FP)/gotmod-probe.go $(FP)/gotmod-fp.ini release/README.txt LICENSE

clean:
	rm -rf build dist

.PHONY: all dll clean
