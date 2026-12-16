package swag

import "time"

// PaymentWindow is how long an international request waits on its postage
// payment before it's cancelled, so it stops holding stock and counting toward
// limits. Most card payments arrive shortly after the request, so a week
// leaves plenty of time to retry a declined card.
const PaymentWindow = 7 * 24 * time.Hour

// PayBy is when a request made at created must have paid its postage.
func PayBy(created time.Time) time.Time { return created.Add(PaymentWindow) }
