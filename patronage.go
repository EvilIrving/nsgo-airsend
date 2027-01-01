package main

import (
	"errors"
	"maps"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/locales"
)

const (
	supporterProductCoffee = "cain.com.airsend.supporter.coffee"
	supporterProductMeal   = "cain.com.airsend.supporter.meal"
	supporterProductPatron = "cain.com.airsend.supporter.patron"
)

func isSupporterProductID(id string) bool {
	switch id {
	case supporterProductCoffee, supporterProductMeal, supporterProductPatron:
		return true
	default:
		return false
	}
}

func supporterRank(id string) int {
	switch id {
	case supporterProductPatron:
		return 3
	case supporterProductMeal:
		return 2
	case supporterProductCoffee:
		return 1
	default:
		return 0
	}
}

func (a *airApp) canShowPatronage(cx *core.Scope) bool {
	if a.forceShowPatronage {
		return true
	}
	return cx.Env().OS() == core.OSIOS && cx.Env().CanPurchase()
}

func (a *airApp) recordVerifiedSupporter(productID string) bool {
	if !isSupporterProductID(productID) {
		return false
	}
	upgraded := false
	a.prefs.Update(func(p prefs) prefs {
		if supporterRank(productID) >= supporterRank(p.SupporterTier) {
			if p.SupporterTier != productID {
				upgraded = true
			}
			p.SupporterTier = productID
		}
		return p
	})
	return upgraded
}

func (a *airApp) initPatronage(cx *core.Scope) {
	if a.offline || cx.Env().OS() != core.OSIOS || !cx.Env().CanPurchase() {
		return
	}
	cx.OnPurchaseUpdate(func(t core.Transaction) {
		if !t.Verified {
			return
		}
		if isSupporterProductID(t.ProductID) {
			a.recordVerifiedSupporter(t.ProductID)
			cx.FinishTransaction(t.ID, nil)
		}
	})
	cx.CurrentEntitlements(func(txs []core.Transaction, err error) {
		if err != nil {
			return
		}
		for _, t := range txs {
			if t.Verified && isSupporterProductID(t.ProductID) {
				a.recordVerifiedSupporter(t.ProductID)
			}
		}
	})
	a.refreshSupporterProducts(cx)
}

func (a *airApp) refreshSupporterProducts(cx *core.Scope) {
	if a.offline || !cx.Env().CanPurchase() {
		return
	}
	cx.Products([]string{
		"cain.com.airsend.supporter.coffee",
		"cain.com.airsend.supporter.meal",
		"cain.com.airsend.supporter.patron",
	}, func(products []core.Product, err error) {
		if err != nil || len(products) == 0 {
			return
		}
		next := maps.Clone(a.supporterPrices.Get())
		if next == nil {
			next = map[string]string{}
		}
		for _, p := range products {
			if p.DisplayPrice != "" {
				next[p.ID] = p.DisplayPrice
			}
		}
		a.supporterPrices.Set(next)
	})
}

func (a *airApp) notifySupportToast(isErr bool, msg string) {
	if a.toaster == nil || msg == "" {
		return
	}
	kind := ui.ToastSuccess
	if isErr {
		kind = ui.ToastError
	}
	a.toaster.Show(ui.ToastContent{Type: kind, Title: msg})
}

func (a *airApp) buySupporterTier(productID string) {
	if a.cx == nil || a.supporterBusy.Get() != "" {
		return
	}
	if a.forceShowPatronage && (a.offline || !a.cx.Env().CanPurchase()) {
		a.recordVerifiedSupporter(productID)
		a.notifySupportToast(false, locales.SupportThanksToast(a.cx))
		return
	}
	if !a.cx.Env().CanPurchase() {
		return
	}
	a.supporterBusy.Set(productID)
	done := func(t core.Transaction, err error) {
		a.supporterBusy.Set("")
		switch {
		case errors.Is(err, core.PurchaseCancelled), errors.Is(err, core.PurchasePending):
			return
		case err != nil:
			a.notifySupportToast(true, err.Error())
		default:
			if t.Verified && isSupporterProductID(t.ProductID) {
				a.recordVerifiedSupporter(t.ProductID)
				a.cx.FinishTransaction(t.ID, nil)
				a.notifySupportToast(false, locales.SupportThanksToast(a.cx))
			}
		}
	}
	switch productID {
	case supporterProductCoffee:
		a.cx.Purchase("cain.com.airsend.supporter.coffee", core.PurchaseOptions{}, done)
	case supporterProductMeal:
		a.cx.Purchase("cain.com.airsend.supporter.meal", core.PurchaseOptions{}, done)
	case supporterProductPatron:
		a.cx.Purchase("cain.com.airsend.supporter.patron", core.PurchaseOptions{}, done)
	default:
		a.supporterBusy.Set("")
	}
}

func (a *airApp) restoreSupporterPurchases() {
	if a.cx == nil || a.supporterBusy.Get() != "" {
		return
	}
	if !a.cx.Env().CanPurchase() {
		return
	}
	a.supporterBusy.Set("restore")
	a.cx.SyncPurchases(func(err error) {
		if err != nil {
			a.supporterBusy.Set("")
			if !errors.Is(err, core.PurchaseCancelled) {
				a.notifySupportToast(true, err.Error())
			}
			return
		}
		a.cx.CurrentEntitlements(func(txs []core.Transaction, err error) {
			a.supporterBusy.Set("")
			if err != nil {
				a.notifySupportToast(true, err.Error())
				return
			}
			found := false
			for _, t := range txs {
				if t.Verified && isSupporterProductID(t.ProductID) {
					a.recordVerifiedSupporter(t.ProductID)
					found = true
				}
			}
			if found {
				a.notifySupportToast(false, locales.SupportRestoredToast(a.cx))
			}
		})
	})
}

func (a *airApp) renderSettingsSupportSection(cx *core.Scope, m uiMetrics) core.Node {
	if !a.canShowPatronage(cx) {
		return nil
	}
	colors := ui.ColorsOf(cx)
	tierBtn := func(testID, productID string, titleFn func() string) core.Node {
		return modernBtn(cx, m, modernBtnSpec{
			TestID:    testID,
			Variant:   modernBtnSecondary,
			Icon:      lucide.Heart,
			StackSafe: true,
			Disabled:  func() bool { return a.supporterBusy.Get() != "" },
			TextFunc: func() string {
				label := titleFn()
				if price := a.supporterPrices.Get()[productID]; price != "" {
					return label + " · " + price
				}
				return label
			},
			OnPress: func() { a.buySupporterTier(productID) },
		})
	}
	return core.View{
		TestID: "settings-support-section",
		Style:  core.Style{Gap: 5},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Symmetric(0, 2)},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.SettingsSectionSupport(cx) },
						Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, FlexGrow: 1},
						StyleFunc:   ui.Colored(colors.Muted),
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						if a.prefs.Get().SupporterTier == "" {
							return nil
						}
						return core.View{
							TestID:    "supporter-active-badge",
							Style:     core.Style{Padding: core.Symmetric(2, 8), CornerRadius: 999, BorderCurve: core.BorderCurveContinuous},
							StyleFunc: ui.Filled(colors.Accent),
							Children: []core.Node{
								core.Text{
									ContentFunc: func() string { return locales.SupportBadge(cx) },
									Style:       core.Style{FontSize: m.subSize - 1, FontWeight: core.FontWeightSemibold},
									StyleFunc:   ui.Colored(func() core.Color { return core.RGB(0xffffff) }),
								},
							},
						}
					}),
				},
			},
			core.View{
				Style:     core.Style{Padding: core.Symmetric(8, 10), CornerRadius: 10, BorderCurve: core.BorderCurveContinuous, Gap: 8},
				StyleFunc: ui.Filled(colors.Inset),
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if a.prefs.Get().SupporterTier != "" {
								return locales.SupportThanksDesc(cx)
							}
							return locales.SupportDesc(cx)
						},
						Style:     core.Style{FontSize: m.subSize},
						StyleFunc: ui.Colored(colors.Muted),
					},
					core.View{
						Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
						Children: []core.Node{
							tierBtn("btn-supporter-coffee", supporterProductCoffee, func() string { return locales.SupportTierCoffee(cx) }),
							tierBtn("btn-supporter-meal", supporterProductMeal, func() string { return locales.SupportTierMeal(cx) }),
							tierBtn("btn-supporter-patron", supporterProductPatron, func() string { return locales.SupportTierPatron(cx) }),
							modernBtn(cx, m, modernBtnSpec{
								TestID:    "btn-supporter-restore",
								Variant:   modernBtnGhost,
								StackSafe: true,
								Disabled:  func() bool { return a.supporterBusy.Get() != "" },
								TextFunc:  func() string { return locales.SupportRestoreBtn(cx) },
								OnPress:   a.restoreSupporterPurchases,
							}),
						},
					},
				},
			},
		},
	}
}
