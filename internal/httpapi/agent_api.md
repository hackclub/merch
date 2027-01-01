# Hack Club Merch: agent API

This API lets an agent review swag requests on Hack Club Merch ({BASE_URL}). It can read
requests and who made them, leave notes for the admins, and ship or reject requests.
An admin makes the API key on the Admin page (API keys tab). The key acts for that admin,
but it only works on `/api/agent/*`. It can't change items, settings or keys.

## Calling it

- Send the key with every call: `Authorization: Bearer merch_…`.
- `POST` bodies must be JSON, sent with `Content-Type: application/json`. Send `{}` when there's nothing to say.
- Errors come back as `{"error": "…"}` with a 4xx or 5xx status. A 409 means the request
  isn't in a state that allows the action (for example, it's already shipped).
- `/api/agent` is open past the site's Orchard login. The key is all you need.

```sh
curl -H "Authorization: Bearer $MERCH_API_KEY" "{BASE_URL}/api/agent/requests?status=pending"
```

## Endpoints

### `GET /api/agent/requests?status=pending`

Lists requests, newest first (at most 500). `status` is one of `awaiting_payment`
(abroad, postage not paid yet; you can't ship these, and the server cancels them by itself at
`pay_by`, 7 days after they were made, so leave them be), `pending` (waiting for review), `dispatched`, `rejected` or
`cancelled`; leave it out to list all of them. Each request has:

- `id`, `status`, `created_at`, `user_id`, `user_email`, `purpose` (`personal`, `teacher`, `club`, `event` or `staff`; anyone can pick `staff`, so check it's a `@hackclub.com` email). Teacher notes include the school, grades / ages and approximate student count before their plan. Teachers have club item eligibility; the usual limits and international postage still apply.
  and `note`: what the requester wrote, word for word (how they'll use it; club and event
  requests must write one, personal ones have none). Read it before you judge the quantities.
- `address` (name, street, city, state, postal code, country and phone).
- `lines`: `{item_id, sku, name, variant, quantity}`. `variant` is the size, for sized items.
- `shipping_fee_cents` and `paid_at`: what the requester paid for postage abroad. The US is free.
- `internal_note`: Markdown notes by admins and agents. The requester never sees it.
- `admin_note`: the note shown to the requester.
- `estimate`: the package, its weight, postage and arrival dates.
- `costs`: what sending it costs Hack Club (items, labor, packaging and postage), in cents.
  Shipped (`dispatched`) requests keep it, priced on what actually shipped. The warehouse
  bills Hack Club only for labor and postage: those parts are its real charges once it has
  them, and `costs_actual` names them (`labor` once it takes the order, `postage` once it's
  mailed and you've refreshed). Items are always at the warehouse's unit costs (what Hack Club
  paid for the stock), and the rest are estimates. The dispatch and refresh replies include both.

### `GET /api/agent/requests/{id}`

One request, with the same fields, plus:

- `requester`: `id`, `email`, `name`, `slack_id`, `verification_status` (from Hack Club
  Auth; `verified` means their identity was checked), `created_at` (their first sign-in),
  `last_login_at` and `imported` (`true` means they're known only from the old request forms).
- `history`: all their other requests (any status, newest first, including requests from before this app).
  Use it to see how much they've already been sent, and how recently.
- `same_address`: other accounts' requests to the same street address and postal code.
  Siblings and club leaders can share an address. Many accounts at one address can also mean
  one person asking many times.
- `emails`: what we emailed the requester about this request, newest first (see below).

### `GET /api/agent/emails`

Every email the site sent, word for word, newest first (100 by default): `id`, `at`, `kind`
(`received`, `dispatched`, `rejected` or `changed`), `request_id`, `to`, `subject`, `preview`, `body`
(plain text), `status` (`sent`, `failed`, or `unsent` when no mailer is set up) and `error`.
Print updates also include `print_run_id` and `print_event_id`.
Filter with `?request_id=`, `?print_run_id=`, `?kind=`, `?status=`; page with `?before=<id>` and `?limit=` (up
to 500). Use it to audit what people are told: wording that's confusing, wrong, or reads oddly.

### `GET /api/agent/items`

Every item: its limits (`max_per_request`, `max_per_user`, `min_per_request`, and
`staff_max_per_request`: the most a `staff` request can have, null = `max_per_request`), who it's
for (`club_only`: clubs, events and staff; `staff_only`: staff alone, like the Orpheus
plushie, so check the requester's `@hackclub.com` email), `visible`, sizes (`variants`) and what it `ships_with`.

### `GET /api/agent/print-runs`

The unified print queue, newest first (at most 500), read-only. Includes staff, author and
legacy runs: `id`, `origin`, `stage`, `version`, `request` (original quantity, artwork,
program and deadline), `approved_quantity`, `sku`, `item_id`, `links` (exact PO/line
evidence), `stock`, `reconcile`, `legacy_review`, `public_note`, `internal_note`,
`shipment_request_id` and `shipment_status`. HQ acts through the Print requests tab;
this API cannot approve, order, release or dispatch a print run.

Stages are `submitted`, `approved`, `ordered`, `in_transit`, `received`, `available`,
`rejected`, `cancelled`. Printing, catalog visibility and outbound parcel status are separate.
A received run can intentionally remain hidden. An available run's first parcel still needs
normal shipment review and international postage payment. Never tell someone it shipped
because the print run became available.

`links` expose ordered quantities, not received quantities: completion covers the entire PO.
Unknown completion dates remain null. Check source `synced_at`, `polled_at` and run
`last_poll_at` separately; stale/missing evidence means “Not yet confirmed in latest copy.”
Stock has warehouse sellable, inbound, open merch holds and available-to-request quantities;
the latter is zero while hidden. Reconciliation requires HQ evidence, not a guessed partial count.

### `GET /api/agent/print-requests`

Compatible staff source records, with `print_run_id` and `print_stage` linking the canonical
run. Original entry metadata stays available; `status`, `sku`, `admin_note` and
`shipment_request_id` reflect current canonical state. Legacy status `stocked` covers both
Received and Available, so use `print_stage` for decisions. Old writes are refused; HQ uses
specific versioned actions in the new queue.

### `POST /api/agent/requests/{id}/notes`

`{"note": "…"}` (1 to 4000 characters of Markdown). Adds a paragraph to the request's internal note,
signed with the key's name and the time. It never replaces what is already there. Write
down what you checked and why you decided, so an admin (or your next run) can follow it.

### `PUT /api/agent/requests/{id}/address`

Updates the shipping address on an unshipped app request (`pending` or `awaiting_payment`) to fix typos
or missing apartment/unit details before dispatch. Send the complete address JSON object:

```json
{"first_name": "Orpheus", "last_name": "Dino", "line_1": "15 Falls Rd", "line_2": "Apt 2", "city": "Shelburne", "state": "VT", "postal_code": "05482", "country": "US", "phone_number": ""}
```

- `first_name`, `last_name`, `line_1`, `city`, `postal_code`, and `country` (2-letter ISO code) are required;
  `phone_number` is required for international addresses (customs). Validation errors return `422`.
- Only `pending` and `awaiting_payment` app requests can be edited. `dispatched`, `rejected`, `cancelled`,
  and imported Fillout requests return `409` (never modify orders already sent to the warehouse).
- **Country cannot be changed (`409`):** changing the destination country affects international postage,
  Stripe payment state, customs confirmation, and the 3 lb international weight limit. Same-country edits
  (including on paid international `pending` requests) are allowed.
- Every change appends an audit line to `internal_note` naming the key, UTC time, and changed fields
  (`old → new`), preserving existing notes. Submitting an identical address is a no-op (`200`, no audit line).

### `POST /api/agent/requests/{id}/dispatch`

Approves a `pending` request and **sends it to the warehouse right away. This mails real
packages, and you can't undo it.** The requester gets an email that it shipped.

```json
{"lines": [{"sku": "Sti/Bra/O&H/Lap", "quantity": 20}], "note": "We sent 20 so there are enough to go around."}
```

- `lines` is optional. List only the lines you want to change. Use a line's `sku`, and
  `quantity` 0 to leave it out. The rest ship as requested. You can send more of a line than
  they asked for, and you can add a visible item that isn't in the request: its item `sku`
  from `/api/agent/items`, or for an item with `variants` (sizes, like T-shirts) one size's
  `sku` (the item's own `sku` is refused with the list of size SKUs). To change a size, give
  the asked-for size's line `quantity` 0 and add the other size's `sku`. An item's
  `max_per_request` (`staff_max_per_request` on a staff request) counts every size together (or what they asked for, if that was more),
  so `[{"sku": "Swa/Shirt/HC/M", "quantity": 0}, {"sku": "Swa/Shirt/HC/L", "quantity": 1}]`
  swaps one M for an L. Sending a different item instead works the same way:
  `[{"sku": "Swa/Shirt/HC/XL", "quantity": 0}, {"sku": "Swa/Shirt/CF/XL", "quantity": 10}]`
  sends 10 Campfire XL shirts in place of 10 Hack Club XL (up to the Campfire shirt's own
  `max_per_request`). An added line comes back with `requested_quantity` 0 and its
  `variant`, and the shipped email lists it ("T-shirt (L): we added 1").
- Abroad, when you change or add lines, the package must still pack at 3 lb or less;
  otherwise you get a 422 and nothing ships.
- `note` is optional and goes in the shipped email to the requester. Say why you sent less
  or left a line out. The email lists a left-out line as "Poster: you asked for 5, we left it
  out of this package" and, when there's a note, says "the note below says why". So the note
  should give the real reason ("so there are enough to go around for everyone"), and never
  suggest we're out of something we have.
- If you send less of a request that was paid by card, the postage is quoted again and the difference
  goes back to the card. Sending more (or a heavier size) never charges the card more. Check `warning` in the reply: it describes anything that an admin must fix by hand.
- The warehouse order has an idempotency key, so you can safely retry after a timeout.

### `POST /api/agent/requests/{id}/lines`

Records that a `dispatched` request the warehouse hasn't mailed yet (no `mailed_at`, no
tracking) ships a different quantity of some lines: less, or back up to what was asked for to
undo an earlier cut. **It doesn't change the warehouse order, and neither may you.** Never edit
or combine an order the warehouse has, through mail.hackclub.com's back office, Zenventory or any
other door: the warehouse (AGH) may already have picked and packed it, and an edit it doesn't
know about ships the wrong box. On 2026-10-26 an agent cut pins on 21 such orders; 10 shipped
with the old contents, 5 were put on hold and AGH's inventory was thrown off. AGH asked us never
to do it again.

To change a dispatched order, write a `Needs a human:` note (`POST …/notes`) saying what should
change and why, and tell Zach. HQ asks AGH to hold and change the order. Call this only after
AGH has confirmed the change, with `warehouse_confirmed_by` naming who confirmed it.

Running low isn't a reason to cut: `in_stock` from the warehouse already leaves out what open
orders have set aside, so a pile of dispatched orders waiting at the warehouse is not a
shortage.

```json
{"lines": [{"sku": "Swa/HC/Pin/1st", "quantity": 1}], "note": "Our enamel pins ran out. More are due around Nov 11.", "warehouse_confirmed_by": "AGH, by email to HQ on Nov 3"}
```

- `warehouse_confirmed_by` is required (up to 200 characters): who confirmed AGH made the
  change, and how. It's added to the request's `internal_note`. Without it you get a 422 and
  nothing changes.
- Each line goes from 0 up to what was asked for. `requested_quantity` keeps what they asked for.
- `note` is added to the requester's note as a new paragraph and goes in the email.
- The requester gets a `changed` email listing only the lines this call changed ("you asked for
  5, we're sending 1", "we're not sending any this time", or "we're sending 5 after all, not 1")
  and what's in the box now. Each call sends one.
- 409 if the request isn't dispatched, was already mailed, or was paid by card (cutting it
  would owe a refund or charge this doesn't make). 422 if `warehouse_confirmed_by` is missing, nothing would change, a line would go
past what was asked for, or nothing would be left.

### `POST /api/agent/requests/{id}/reject`

`{"note": "…"}` rejects a `pending` or `awaiting_payment` request. The note goes in the
email to the requester, so write it to them: kind, short and specific. A card payment is refunded in
full. If the refund fails, you get a 502 and the request stays open. If Stripe holds the refund
for a person to approve, the 502 says so: leave a `Needs a human:` note and don't retry until it's approved.

### `POST /api/agent/requests/{id}/refresh`

`{}` asks mail.hackclub.com for a `dispatched` request's tracking and saves its
`tracking_number` and `carrier` (empty when it has none), `mailed_at` (null until it gives a
mailing date), and what the warehouse charged (`warehouse_costs`: `labor_cents`, and
`postage_cents` once it's mailed;
`contents_cents` is the warehouse's own stock value, not a charge, and isn't used in `costs`). Returns the request, with `costs` and `costs_actual` updated. A 409
means it hasn't been dispatched. Nothing pulls tracking on its own; use the bulk refresh
below on later runs. An empty `tracking_number` right after a refresh
means mail.hackclub.com has none. It doesn't say whether the package was mailed; `mailed_at` does:

- `mailed_at` is null: mail.hackclub.com has no mailing date yet. Don't promise the requester a
  tracking number: it may never get one.
- `mailed_at` is set: it was mailed without a tracking number, as some letters are. That doesn't
  mean it's lost, delivered or cancelled.

Neither is a sync problem in merch, which saves whatever mail.hackclub.com returns.

### `POST /api/agent/requests/refresh`

Start each scheduled run with `{}`. This pulls tracking and warehouse charges for up to
60 dispatched requests from the last 90 days that have a warehouse order but no postage yet,
in ascending request ID order. It returns:

```json
{"checked":60,"updated":60,"mailed":0,"failed":0,"left":9,"next":123,"tracking_ids":[],"mailed_ids":[]}
```

- `checked` counts attempted warehouse pulls; `updated` counts successful saves, even if
  nothing changed; `mailed` counts successful pulls that acquired postage; `failed` counts
  failed pulls.
- `left` > 0 means call again with `{"after": <next>}`. `next` is the last ID this call
  **attempted**, including failures, not the last successful ID. It is null when `left` is 0.
  Keep passing the returned cursor until `left` is 0, even when requests remain unmailed.
- `tracking_ids` lists successful pulls that acquired or changed a nonempty tracking number
  or its carrier; `mailed_ids` lists successful pulls that acquired postage. Both are empty
  arrays when there are no such changes.

`after` must be a nonnegative integer request ID (invalid values return 400). Requests
that acquire postage drop out of later calls. Failed pulls are passed over during pagination
and retried on the next scheduled run, which starts again with `{}` and no cursor.
This is a live scan: requests that become eligible behind the cursor wait for that next run.
Use the per-request refresh above for a specific request or one outside the 90-day window.

## Leaving a request for a human

If you aren't sure, don't ship or reject it. Add a note that starts with `Needs a human:`
and says what you'd need to know. It stays `pending`, so your next run will see it again.
If you find your own `Needs a human:` note and no admin has written since, skip the request.

## Reviewing

Each request is reviewed before it ships. There's no cooldown between requests. Item
limits are already checked when the request is made. Your job is the judgment that the
rules can't make. Hack Club aims to spend at most $50 per new teenager who joins and ships a
project. Use `costs` to see what a request costs, and judge whether it's worth it. Things to
weigh: whether the reason (`note`, `purpose`) fits the quantities; what they were sent before
(`history`); repeated requests to one address (`same_address`); and whether the requester is a real
Hack Club member (`verification_status`, `slack_id`, and how long ago they joined).
