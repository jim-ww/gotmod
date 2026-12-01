# make            build the DLLs and the release zips in dist/
# make dll        build build/version.dll and the plugins only
# make clean

FP := mods/first-person
DMG := mods/damage-numbers
ZIPS := dist/gotmod-first-person.zip dist/gotmod-damage-numbers.zip
DLLS := build/version.dll build/gotmod-fp.dll build/gotmod-dmg.dll

all: $(ZIPS)

dll: $(DLLS)

$(DLLS) &: $(wildcard hook/*.go hook/*.c hook/native/*.c hook/native/*.h sig/*.go) hook/build.sh go.mod go.sum
	hook/build.sh

# each zip holds its own copy of version.dll, the plugin and its settings,
# README.txt and LICENSE
dist/gotmod-first-person.zip: build/version.dll build/gotmod-fp.dll $(FP)/gotmod-fp.ini release/first-person/README.txt LICENSE cmd/mkzip/main.go
	mkdir -p dist
	go run ./cmd/mkzip $@ $(filter-out cmd/%,$^)

dist/gotmod-damage-numbers.zip: build/version.dll build/gotmod-dmg.dll $(DMG)/gotmod-dmg.ini release/damage-numbers/README.txt LICENSE cmd/mkzip/main.go
	mkdir -p dist
	go run ./cmd/mkzip $@ $(filter-out cmd/%,$^)

clean:
	rm -rf build dist

.PHONY: all dll clean
