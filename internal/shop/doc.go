// Package shop is a small online shop made of real processes, twelve ways for it to go wrong, and
// the recorder that turns an outage into an incident.Snapshot.
//
//	gateway -> orders -> catalog-cache
//	                  -> payments -> cardnet (the card provider: a third party)
//
// # Using it
//
// Any binary that starts a stack must call MaybeRunService first thing in main, because the stack
// re-executes the binary once per service:
//
//	func main() {
//		shop.MaybeRunService()
//		...
//	}
//
// Then, in the same process:
//
//	st, err := shop.Start(ctx, shop.StartOptions{Incident: "inc-04"})
//	defer st.Close()
//	alert, err := st.WaitAlert(ctx)            // the alert has fired
//	snap, err := st.Capture(ctx)               // waits for the evidence window, then freezes it
//	err = st.Apply(ctx, key, fix, plan)        // safe to repeat with the same key
//	done, err := st.Applied(ctx, key)          // did an earlier attempt finish?
//	ok, why := st.Healthy(ctx)                 // has the alert condition cleared?
//	err = st.WaitHealthy(ctx)                  // or wait for it
//
// Applied keys are kept in the data directory, so they outlive the caller. To let the whole shop
// outlive the caller, run it on its own (`shop run -incident inc-04 -addr 127.0.0.1:7341`) and use
// Dial, whose Client has the same Apply, Applied, Healthy and WaitHealthy. Both satisfy Control.
//
// That API listens on loopback only and refuses requests a web page could have made.
//
// Starting again with a DataDir where a fix was applied brings the shop back in its fixed state.
//
// CaptureAll records incidents into <root>/incidents and <root>/truth. TruthFor gives the ground
// truth of a snapshot from a live run; it is for evals and replay export only.
//
// Services die with the process that started them, even if that process is killed outright.
package shop
