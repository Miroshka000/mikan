package addonspec

import "fmt"

// The contract of payment.provider in points.yaml (§8.14, §16.3): it is of the panel and the six
// official adapters, and no reference for authors has it. The examples of the items are the kinds
// of the lane payments in inbox.yaml.

// Sides that give a PaymentError.
const (
	PaymentErrorByAdapter = "adapter"
	PaymentErrorByPanel   = "panel"
)

// PaymentError is what a code of an answer means, or of the panel's when there was no good one.
// Retry false is a refusal, true a method that does not answer now.
type PaymentError struct {
	By    string `yaml:"by"`
	Retry bool   `yaml:"retry"`
	Ru    string `yaml:"ru"`
	En    string `yaml:"en"`
}

// PaymentWebhook bounds a provider's notification before it becomes payment.webhook. BodyMax is a
// size such as 64KiB; RetryAfterS goes with the 503 of a method that does not answer, or has InHandMax
// notifications in hand, or was given PerSecondMax within a second, or PerAddress of one sender.
type PaymentWebhook struct {
	BodyMax      string                `yaml:"body_max"`
	InHandMax    int                   `yaml:"in_hand_max"`
	PerSecondMax int                   `yaml:"per_second_max"`
	PerAddress   PaymentWebhookAddress `yaml:"per_address"`
	Headers      PaymentWebhookHeaders `yaml:"headers"`
	RetryAfterS  int                   `yaml:"retry_after_s"`
}

// PaymentWebhookAddress is the part of InHandMax and PerSecondMax one address takes, an IPv6 one with
// its /64. For RefusedForS after a refused notification it is RefusedPerSecondMax a second.
type PaymentWebhookAddress struct {
	InHandMax           int `yaml:"in_hand_max"`
	PerSecondMax        int `yaml:"per_second_max"`
	RefusedPerSecondMax int `yaml:"refused_per_second_max"`
	RefusedForS         int `yaml:"refused_for_s"`
}

// PaymentWebhookHeaders bound the headers of a notification once those of Dropped, and those that
// start with one of DroppedPrefixes, are out.
type PaymentWebhookHeaders struct {
	NamesMax        int      `yaml:"names_max"`
	TotalMax        string   `yaml:"total_max"`
	Dropped         []string `yaml:"dropped"`
	DroppedPrefixes []string `yaml:"dropped_prefixes"`
}

// PaymentVerify is what /verify takes from a payment adapter beside SecretVerify, at most
// PerItemMax times an item.
type PaymentVerify struct {
	PerItemMax int             `yaml:"per_item_max"`
	Algs       Ordered[Text]   `yaml:"algs"`
	Vectors    []PaymentVector `yaml:"vectors"`
}

// PaymentVector is a MAC, in hex, of Data, or of the bytes DataBase64 stands for.
type PaymentVector struct {
	Alg        string `yaml:"alg"`
	Secret     string `yaml:"secret"`
	Data       string `yaml:"data"`
	DataBase64 string `yaml:"data_base64"`
	MAC        string `yaml:"mac"`
}

// checkPaymentAlgs refuses an algorithm of a point that egress.yaml has too: that file is for every
// addon and its reference, so the algorithm would be open to all.
func (c *Contract) checkPaymentAlgs() error {
	for _, name := range c.Points.Points.Keys {
		v := c.Points.Points.Items[name].Verify
		if v == nil {
			continue
		}
		for _, alg := range v.Algs.Keys {
			if _, public := c.Egress.Verify.Algs.Get(alg); public {
				return fmt.Errorf("points.yaml %s: the algorithm %s is in egress.yaml too", name, alg)
			}
		}
	}
	return nil
}
