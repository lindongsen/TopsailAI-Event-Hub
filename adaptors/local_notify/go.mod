// The local notification adaptor is an independent module so it can be lifted
// into its own repository and released on its own schedule. It depends on nothing
// but the Go standard library and the shared protocol package, which is what
// keeps that possible.
module eventhub/adaptor-local-notify

go 1.25.12

require eventhub/adaptorprotocol v0.0.0

replace eventhub/adaptorprotocol => ../shared
