// Package refuse holds the errors that a person can do something about, each
// with its own HTTP status.
package refuse

import (
	"errors"
	"net/http"
)

var (
	Denied  = New(http.StatusForbidden, "access denied")
	Invalid = New(http.StatusBadRequest, "invalid request")
)

// A hold is the only state in which WHM can create a missing account.
// Its queue is independent of the old account's activity and undo records.
var AccountChanged = New(http.StatusConflict, "The account or recovery point changed. Refresh the recovery review.")
var AccountPackageInvalid = New(http.StatusBadRequest, "The package needs a home directory and matching cPanel account configuration.")
var AccountUnconfirmed = errors.New("Check the cPanel transfer report and account status before taking further action. The creation request may still be running.")
var ActivityInvalid = New(http.StatusBadRequest, "Use 0 to 36500 days for activity and alerts, and 0 to 8760 hours for recent jobs.")

var PublicationUnknown = errors.New("snapshot publication could not be confirmed")

var GroupChanged = New(http.StatusConflict, "the group job or its matching accounts changed. Review the current selection")

var Missing = New(http.StatusBadRequest, "item unavailable")
var TooLarge = New(http.StatusBadRequest, "The result exceeded the size limit. Choose a smaller selection.")
var Busy = New(http.StatusConflict, "another operation is in progress")

// Reserve 5% or 1 GiB, whichever is greater. Includes space consumed by
// other jobs while a download is being prepared.
var LowSpace = errors.New("insufficient free space on the staging volume")

var (
	StorageChanged = New(http.StatusConflict, "destination changed. Refresh storage and check the selection")
	StorageUnknown = New(http.StatusBadRequest, "could not verify the destination")
)
