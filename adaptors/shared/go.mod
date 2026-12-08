// The shared protocol package is a module of its own so every adaptor project can
// depend on it without depending on the Event Hub module. An adaptor is an
// independent program that may live in its own repository, so it must be able to
// build with nothing but the Go toolchain and this one package.
module eventhub/adaptorprotocol

go 1.25.12
