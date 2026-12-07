package api

// OpenRouterBudget is the unified credit meter used by the dashboard and routing.
//
// Priority:
//  1. Key spending limit (optional routing cap) - this is the allowance / cycle meter
//  2. Account purchased/used totals - only when the key has no limit
//
// Account lifetime totals must not override a key limit: a key can show $0 used of
// a $50 limit while lifetime account usage looks nearly exhausted.
type OpenRouterBudget struct {
	Usage     float64
	Limit     float64
	Remaining float64
	Source    string  // "account" when account meter is shown; "" for key/cap meter
	Cap       float64 // routing/key cap used as 100% reference when > 0
	HasLimit  bool
}

// ComputeOpenRouterBudget derives a single usage/limit/remaining view from an
// OpenRouter key snapshot, optional account credits, and optional routing cap.
func ComputeOpenRouterBudget(usage float64, limit, limitRemaining *float64, account *OpenRouterAccountCredits, routingCap float64) OpenRouterBudget {
	hasAccount := account != nil && account.TotalCredits > 0
	accountCredits := 0.0
	accountUsage := 0.0
	accountAvail := 0.0
	if hasAccount {
		accountCredits = account.TotalCredits
		accountUsage = account.TotalUsage
		accountAvail = accountCredits - accountUsage
		if accountAvail < 0 {
			accountAvail = 0
		}
	}

	hasKeyLimit := limit != nil && *limit > 0
	effectiveLimit := 0.0
	if hasKeyLimit {
		effectiveLimit = *limit
	}
	if routingCap > 0 {
		effectiveLimit = routingCap
	}

	if effectiveLimit > 0 {
		// Routing cap without a key limit: keep the account meter, attach cap for %.
		if !hasKeyLimit && hasAccount {
			return OpenRouterBudget{
				Usage:     accountUsage,
				Limit:     accountCredits,
				Remaining: accountAvail,
				Source:    "account",
				Cap:       routingCap,
				HasLimit:  true,
			}
		}

		rem := 0.0
		if limitRemaining != nil {
			rem = *limitRemaining
		} else if hasKeyLimit {
			rem = *limit - usage
		}
		if rem < 0 {
			rem = 0
		}

		used := usage
		if hasKeyLimit && limitRemaining != nil {
			used = *limit - *limitRemaining
			if used < 0 {
				used = 0
			}
		}

		b := OpenRouterBudget{
			Usage:     used,
			Limit:     effectiveLimit,
			Remaining: rem,
			HasLimit:  true,
		}
		if routingCap > 0 {
			b.Cap = routingCap
		} else if hasKeyLimit {
			b.Cap = *limit
		}
		return b
	}

	if hasAccount {
		return OpenRouterBudget{
			Usage:     accountUsage,
			Limit:     accountCredits,
			Remaining: accountAvail,
			Source:    "account",
			HasLimit:  true,
		}
	}

	return OpenRouterBudget{Usage: usage}
}
