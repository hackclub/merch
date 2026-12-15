package swag

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// Valid fields isolate permission and stage rules. Field guards have their own cases below.
func TestApplyPrintActionStageAndActorMatrix(t *testing.T) {
	now := time.Date(2026, 11, 11, 16, 0, 0, 0, time.UTC)
	approved, created := now.Add(-time.Hour), now.Add(-30*time.Minute)
	address := &Address{FirstName: "Demo", LastName: "Person", Line1: "123 Example Lane", City: "Exampleville", State: "VT", PostalCode: "05401", Country: "US"}
	stages := []PrintStage{PrintSubmitted, PrintApproved, PrintOrdered, PrintInTransit, PrintReceived, PrintAvailable, PrintRejected, PrintCancelled}
	actions := []struct {
		name, stages string
		requester    bool
	}{
		{"approve", "submitted", false}, {"reject", "submitted approved", false},
		{"cancel", "submitted approved ordered in_transit", true}, {"dispatch", "ordered", false},
		{"update", "submitted approved ordered in_transit received available", false},
		{"preferences", "*", true}, {"first_shipment", "submitted approved ordered in_transit received", true},
		{"retry_notifications", "*", false}, {"resolve_notification", "*", false},
		{"review_order", "approved ordered in_transit", false}, {"review_receipt", "received available", false},
		{"link", "approved ordered", false}, {"replace_links", "approved ordered", false},
		{"observe", "*", false}, {"release", "received", false}, {"audit_legacy", "*", false},
		{"unknown", "", false},
	}
	actors := []struct {
		name  string
		actor PrintActor
	}{
		{"HQ", PrintActor{ID: 1, Admin: true}}, {"requester", PrintActor{ID: 1}},
		{"other requester", PrintActor{ID: 2}}, {"PO worker", PrintActor{Automatic: true}},
	}
	for _, action := range actions {
		for _, stage := range stages {
			for _, who := range actors {
				t.Run(action.name+"/"+string(stage)+"/"+who.name, func(t *testing.T) {
					r := PrintRunState{UserID: 1, Stage: stage, Origin: "staff", PrintRunData: PrintRunData{ApprovedQuantity: 800, ApprovedAt: &approved, Revision: 1, SKU: "Demo/Card", ItemID: 1, ReviewedExistingOrder: true}, Request: PrintRunRequest{Product: "postcard_4x6", Quantity: 800, InitialQuantity: 25, Address: address}, ListingReady: true, NotificationUncertain: true, LegacyShipmentMatches: true}
					p := PrintPOEvidence{PrintPOLink: PrintPOLink{POID: 12, LineID: 34, SKU: "Demo/Card"}, Quantity: 800, CreatedAt: &created, SyncedAt: now, PolledAt: now, Completed: true}
					a := PrintAction{Action: action.name, ActorID: who.actor.ID, ApprovedQuantity: 800, Specifications: "Art and quantity checked", Note: "Demo public update", ETASource: "Demo warehouse", ConfirmationURL: "https://example.com/confirmation", CancellationDisposition: "No goods dispatched", SKU: "Demo/Card", ItemID: 1, Evidence: []PrintPOEvidence{p}, InitialQuantity: 25, Address: address, ReleaseStatus: StatusPending, Sellable: 800, DeliveryOutcome: "sent", Auto: who.actor.Automatic}
					if action.name == "review_receipt" || action.name == "observe" || action.name == "replace_links" || action.name == "release" {
						r.Links = []PrintPOEvidence{p}
					}
					if action.name == "audit_legacy" {
						r.LegacyReview = true
					}
					want := action.stages == "*" || strings.Contains(" "+action.stages+" ", " "+string(stage)+" ")
					if action.name == "observe" {
						want = who.actor.Automatic
					} else if action.name == "release" && who.actor.Automatic {
						// The PO worker releases a received run once it's ready (PrintAutoReleaseReady).
					} else {
						want = want && (who.actor.Admin || who.name == "requester" && action.requester)
						if who.name == "requester" && action.name == "cancel" && stage != PrintSubmitted && stage != PrintApproved {
							want = false
						}
					}
					before := r
					before.Links = append([]PrintPOEvidence(nil), r.Links...)
					next, err := ApplyPrintAction(r, a, who.actor, now)
					if (err == nil) != want {
						t.Fatalf("allowed=%v want %v: %v", err == nil, want, err)
					}
					if !reflect.DeepEqual(before, r) {
						t.Fatal("policy mutated its input")
					}
					if want {
						expected := stage
						switch action.name {
						case "approve":
							expected = PrintApproved
						case "reject":
							expected = PrintRejected
						case "cancel":
							expected = PrintCancelled
						case "dispatch":
							expected = PrintInTransit
						case "release":
							expected = PrintAvailable
						case "observe":
							if stage == PrintApproved || stage == PrintOrdered || stage == PrintInTransit {
								expected = PrintReceived
							}
						}
						if next.Run.Stage != expected {
							t.Fatalf("next stage %s want %s", next.Run.Stage, expected)
						}
					}
				})
			}
		}
	}
}

func TestApplyPrintActionRequiredFields(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		action  string
		stage   PrintStage
		message string
	}{
		{"approve", PrintSubmitted, "review artwork"}, {"reject", PrintSubmitted, "reason and revision"},
		{"cancel", PrintSubmitted, "cancellation reason"}, {"update", PrintApproved, "add an update"},
		{"first_shipment", PrintApproved, "valid first quantity"}, {"resolve_notification", PrintApproved, "provider delivery evidence"},
		{"review_order", PrintApproved, "quantity, specifications"}, {"review_receipt", PrintReceived, "warehouse confirmation"},
		{"link", PrintApproved, "printer confirmation"}, {"replace_links", PrintApproved, "printer confirmation"},
		{"release", PrintReceived, "confirmed sellable stock"}, {"audit_legacy", PrintReceived, "original order"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			_, err := ApplyPrintAction(PrintRunState{UserID: 1, Stage: tc.stage}, PrintAction{Action: tc.action}, PrintActor{ID: 1, Admin: true}, now)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("%v want %q", err, tc.message)
			}
		})
	}
}

func TestPrintRunFinishByHQ(t *testing.T) {
	now := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	hq := PrintActor{ID: 9, Admin: true}
	run := func(stage PrintStage, product string) PrintRunState {
		return PrintRunState{UserID: 1, Stage: stage, Origin: "staff", Request: PrintRunRequest{Product: product, Quantity: 500}}
	}
	got, err := ApplyPrintAction(run(PrintSubmitted, "postcard_4x6"), PrintAction{Action: "approve", ApprovedQuantity: 500, Specifications: "Checked", Finish: "natural_textured"}, hq, now)
	if err != nil || got.Run.Finish != "natural_textured" {
		t.Fatalf("approve with paper: %v %+v", err, got.Run.PrintRunData)
	}
	if got, err := ApplyPrintAction(run(PrintSubmitted, "postcard_4x6"), PrintAction{Action: "approve", ApprovedQuantity: 500, Specifications: "Checked"}, hq, now); err != nil || got.Run.Finish != "" {
		t.Fatalf("approve without paper keeps the request's: %v %q", err, got.Run.Finish)
	}
	for _, tc := range []struct{ product, finish string }{{"postcard_4x6", "gloss"}, {"poster_11x17", "linen"}, {"custom", "matte"}} {
		if _, err := ApplyPrintAction(run(PrintSubmitted, tc.product), PrintAction{Action: "approve", ApprovedQuantity: 500, Specifications: "Checked", Finish: tc.finish}, hq, now); err == nil || !strings.Contains(err.Error(), "paper") {
			t.Errorf("%s on %s: %v", tc.product, tc.finish, err)
		}
	}
	created := now.Add(-time.Hour)
	p := PrintPOEvidence{PrintPOLink: PrintPOLink{POID: 1, LineID: 2, SKU: "Demo/Card"}, Quantity: 500, CreatedAt: &created, SyncedAt: now, PolledAt: now}
	approved := run(PrintApproved, "postcard_4x6")
	approved.ApprovedQuantity = 500
	if got, err := ApplyPrintAction(approved, PrintAction{Action: "link", SKU: "Demo/Card", ConfirmationURL: "https://example.com/c", Evidence: []PrintPOEvidence{p}, Finish: "matte"}, hq, now); err != nil || got.Run.Finish != "matte" {
		t.Fatalf("link with paper: %v %q", err, got.Run.Finish)
	}
	// HQ corrects the paper of a run already printed, with no other update needed.
	available := run(PrintAvailable, "postcard_4x6")
	available.ItemID = 3
	got, err = ApplyPrintAction(available, PrintAction{Action: "update", Finish: "natural_textured"}, hq, now)
	if err != nil || got.Run.Finish != "natural_textured" || !got.RecordEvent || got.Notify {
		t.Fatalf("paper correction: %v %+v", err, got)
	}
	if _, err := ApplyPrintAction(available, PrintAction{Action: "update", Finish: "natural_textured"}, PrintActor{ID: 1}, now); err == nil {
		t.Fatal("requesters can't change the paper")
	}
}

func TestPrintAutoReleaseReady(t *testing.T) {
	address := &Address{FirstName: "Demo", LastName: "Person", Line1: "123 Example Lane", City: "Exampleville", State: "VT", PostalCode: "05401", Country: "US"}
	ready := func() PrintRunState {
		return PrintRunState{UserID: 1, Stage: PrintReceived, Origin: "staff", PrintRunData: PrintRunData{ApprovedQuantity: 500, SKU: "Demo/Card", ItemID: 3},
			Request: PrintRunRequest{Product: "postcard_4x6", Quantity: 500, InitialQuantity: 25, Address: address}}
	}
	if !PrintAutoReleaseReady(ready()) {
		t.Fatal("a reconciled received run with a first shipment is ready")
	}
	noFirst := ready()
	noFirst.Request.InitialQuantity, noFirst.Request.Address = 0, nil
	if PrintAutoReleaseReady(noFirst) {
		t.Fatal("staff runs pick a first shipment before release")
	}
	for name, change := range map[string]func(*PrintRunState){
		"ordered":       func(r *PrintRunState) { r.Stage = PrintOrdered },
		"available":     func(r *PrintRunState) { r.Stage = PrintAvailable },
		"reconcile":     func(r *PrintRunState) { r.Reconcile = true },
		"stale":         func(r *PrintRunState) { r.SourceStale = true },
		"poll error":    func(r *PrintRunState) { r.PollError = "Not yet confirmed in latest copy" },
		"no item":       func(r *PrintRunState) { r.ItemID = 0 },
		"no sku":        func(r *PrintRunState) { r.SKU = "" },
		"legacy review": func(r *PrintRunState) { r.LegacyReview = true },
		"legacy":        func(r *PrintRunState) { r.Origin = "legacy" },
		"bad address":   func(r *PrintRunState) { r.Request.Address = &Address{Country: "US"} },
		"no address":    func(r *PrintRunState) { r.Request.Address = nil },
		"over approved": func(r *PrintRunState) { r.Request.InitialQuantity = 501 },
		"has parcel":    func(r *PrintRunState) { id := int64(4); r.ShipmentRequestID = &id },
	} {
		r := ready()
		change(&r)
		if PrintAutoReleaseReady(r) {
			t.Errorf("%s: ready", name)
		}
	}
}
