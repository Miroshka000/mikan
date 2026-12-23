package bottext

import "mikan/internal/textutil"

// The bot's own words in both languages. The admin's texts replace the ones marked
// "admin" when set.
type WordTable struct {
	Welcome, Main, Renew, Expiring, Expired, Traffic90, TrafficEnd string // admin
	Reissued                                                       string // admin: the new link the admin issued, told to the owner
	Channel, FreeButton                                            string // admin: the channel's screen, the free plan's button

	Back, YesUnbind, Cancel, Subscriptions, OpenPage, Support, Promo   string
	SubTitle, DevicesTitle, ConnectTitle, SwitchTitle                  string
	StateActive, StateExpiring, StateLimited, StateExpired, StateOff   string
	Forever, TermUntil, NoLimit, TrafficOf, TrafficNoLimit, Resets     string
	DevicesNone, DevicesOff, DevicesNote, ConfirmUnbind, Unbound, Wait string
	// The admin's unbind rules: what is left in the window, the pause of an unbound device.
	UnbindLeft, ReturnNote, ConfirmReturn, UnbindFailed          string
	UnbindOff, ReturnNever, ConfirmNever                         string
	PerDay, PerWeek, PerMonth, PerDays, Hours                    string
	ConnectText, Linked, AlreadyLinked, LinkExpired, LinkInvalid string
	LinkLimit, NoSub, SharedPlace, Device, JustNow               string
	// Taking a subscription off the Telegram account: it keeps working in the apps.
	RemoveSub, ConfirmRemove, YesRemove, Removed, RemoveKept string
	// A subscription already linked to another account is moved only if its owner agrees.
	TransferAsk, TransferAllow, TransferDeny, TransferAsked, TransferBusy, TransferDone string
	TransferDenied, TransferDeniedNew, TransferStale, TransferNotice                    string
	MinAgo, HoursAgo, Yesterday, DaysAgo                                                string
	Months                                                                              [12]string
	Commands                                                                            string
	// MenuApp is the Mini App button next to the input field. It shares the row with the
	// field: a long one leaves no room to type on a phone.
	MenuApp string

	// The shop.
	BalanceButton, BalanceTitle, BalanceHint, BalanceOff, BalanceLow, BalancePaid, PayBalance, TopupButton, TopupTitle, TopupAmountAsk, TopupFrom, TopupTo, TopupFromTo, TopupPay, TopupShot, TopupFirst, TopupSent, TopupBad, TopupMany, TopupNone, TopupCancelled, TopupApproved, TopupRejected, OpTopup, OpSpend, OpRefund, OpAdjust string
	Buy, BuyAnother, BuyTitle, RenewTitle, PayHow, CarryOver, PayStars, PayCard, PayCrypto, PayAddon, PayButton, Invoice, PayNew, PayRenew                                                                                                                                                                                              string
	NotForSale, PayUnavailable, TooManyInvoices, PaidNew, PaidRenew                                                                                                                                                                                                                                                                     string
	Trial, TrialDone, TrialUsed, TrialOff, TrialOpen, TrialFail                                                                                                                                                                                                                                                                         string
	TrialPaid, TrialTitle                                                                                                                                                                                                                                                                                                               string // the priced trial: its button with the price, its title over the ways to pay
	TrialNotGiven                                                                                                                                                                                                                                                                                                                       string // a paid trial not given, its money back by hand
	PickTerm, PriceFrom                                                                                                                                                                                                                                                                                                                 string
	PoolOut                                                                                                                                                                                                                                                                                                                             string // a traffic pool used up

	// TopupPhotoUsed: the screenshot of a transfer is of a top-up submitted before.
	TopupPhotoUsed string

	// The channel a subscriber must join, and the free plan.
	ChannelJoin, ChannelCheck, ChannelNotYet             string
	FreeDone, FreeActive, FreeOff, FreeFail, FreeChannel string

	// Traffic packages.
	BuyTraffic, TrafficTitle, PayPackage, PackageGone, PaidPackage, PlusPackages string

	// One more device.
	BuyDevice, DeviceTitle, DeviceNow, DeviceKeep, DeviceUntil, DeviceLeft, PayDevice, DeviceGone, PaidDevice, RefundedDevice string

	// A refund takes back what the payment gave.
	RefundedNew, RefundedRenew, RefundedPackage, RefundedGone string

	// The subscriber's own new link: the button, the question and what comes of it. NewLinkWait
	// is the line over the subscription screen once the limit is reached; NewLinkLater says the
	// same when the panel does not say when the limit ends.
	NewLink, NewLinkConfirm, NewLinkYes, NewLinkDone, NewLinkOff, NewLinkFailed, NewLinkWait, NewLinkLater string
	// TryAgain is the screen of the bot of 3.x while the panel does not answer it.
	TryAgain string
	// The bot of 3.x: the button that copies the link, and what the panel asks before a subscription
	// is taken off the account.
	CopyLink, RemoveAsked string
	// OnlineLimit replaces "N of M" for a user whose limit counts devices online at once;
	// OnlineNote tells the same on the devices screen.
	OnlineLimit, OnlineNote string
}

// Words is the words of lang (textutil.Lang: English for "en", Russian for anything else).
func Words(lang string) *WordTable { return textutil.ByLang(lang, &ru, &en) }
