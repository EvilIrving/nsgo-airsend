#!/usr/bin/env swift
import CoreGraphics
import CoreText
import Foundation
import ImageIO
import UniformTypeIdentifiers

struct RGB {
    let r: CGFloat, g: CGFloat, b: CGFloat
    init(_ hex: UInt32) {
        self.r = CGFloat((hex >> 16) & 0xFF) / 255.0
        self.g = CGFloat((hex >> 8) & 0xFF) / 255.0
        self.b = CGFloat(hex & 0xFF) / 255.0
    }
    func cgColor(alpha: CGFloat = 1.0) -> CGColor {
        CGColor(srgbRed: r, green: g, blue: b, alpha: alpha)
    }
}

func makeOpaqueContext(width: Int, height: Int) -> CGContext {
    let cs = CGColorSpace(name: CGColorSpace.sRGB)!
    let ctx = CGContext(
        data: nil,
        width: width,
        height: height,
        bitsPerComponent: 8,
        bytesPerRow: width * 4,
        space: cs,
        bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue
    )!
    ctx.translateBy(x: 0, y: CGFloat(height))
    ctx.scaleBy(x: 1, y: -1)
    return ctx
}

func loadCGImage(_ path: String) -> CGImage {
    let url = URL(fileURLWithPath: path) as CFURL
    guard let src = CGImageSourceCreateWithURL(url, nil),
          let img = CGImageSourceCreateImageAtIndex(src, 0, nil) else {
        fatalError("Failed to load image: \(path)")
    }
    return img
}

func saveJPEG(_ ctx: CGContext, to path: String, quality: CGFloat = 0.94) throws {
    let img = ctx.makeImage()!
    let url = URL(fileURLWithPath: path) as CFURL
    let dest = CGImageDestinationCreateWithURL(url, UTType.jpeg.identifier as CFString, 1, nil)!
    let props = [kCGImageDestinationLossyCompressionQuality: quality] as CFDictionary
    CGImageDestinationAddImage(dest, img, props)
    if !CGImageDestinationFinalize(dest) {
        throw NSError(domain: "ComposeScreenshots", code: 1)
    }
}

func fontNameForLocale(_ locale: String, bold: Bool) -> String {
    switch locale {
    case "zh-Hans":
        return bold ? "PingFangSC-Semibold" : "PingFangSC-Regular"
    case "zh-Hant":
        return bold ? "PingFangTC-Semibold" : "PingFangTC-Regular"
    case "ja":
        return bold ? "HiraginoSans-W6" : "HiraginoSans-W3"
    case "ko":
        return bold ? "AppleSDGothicNeo-Bold" : "AppleSDGothicNeo-Regular"
    default:
        return bold ? "HelveticaNeue-Bold" : "HelveticaNeue"
    }
}

func makeLine(_ text: String, fontName: String, size: CGFloat, color: CGColor) -> (CTLine, CGFloat, CGFloat) {
    let font = CTFontCreateWithName(fontName as CFString, size, nil)
    let attrs: [CFString: Any] = [
        kCTFontAttributeName: font,
        kCTForegroundColorAttributeName: color
    ]
    let attrStr = CFAttributedStringCreate(nil, text as CFString, attrs as CFDictionary)!
    let line = CTLineCreateWithAttributedString(attrStr)
    var ascent: CGFloat = 0, descent: CGFloat = 0, leading: CGFloat = 0
    let w = CGFloat(CTLineGetTypographicBounds(line, &ascent, &descent, &leading))
    return (line, w, ascent)
}

func drawCenteredText(_ text: String, centerX: CGFloat, y: CGFloat, size: CGFloat, bold: Bool, locale: String, color: CGColor, in ctx: CGContext) {
    let fontName = fontNameForLocale(locale, bold: bold)
    let maxW = CGFloat(ctx.width) - 116.0
    var (line, w, ascent) = makeLine(text, fontName: fontName, size: size, color: color)
    if w > maxW && w > 0 {
        let fittedSize = max(22.0, floor(size * (maxW / w)))
        (line, w, ascent) = makeLine(text, fontName: fontName, size: fittedSize, color: color)
    }
    ctx.saveGState()
    ctx.textMatrix = CGAffineTransform(scaleX: 1, y: -1)
    ctx.textPosition = CGPoint(x: centerX - w * 0.5, y: y + ascent)
    CTLineDraw(line, ctx)
    ctx.restoreGState()
}

struct SlideText {
    let idx: String
    let title: String
    let sub: String
}

let localeSlides: [(String, [SlideText])] = [
    ("en-US", [
        SlideText(idx: "01", title: "Direct Wi-Fi & Hotspot Transfer", sub: "No accounts, no QR codes, no cloud servers"),
        SlideText(idx: "02", title: "Original Photos, Live Photos & 4K", sub: "Batch stream with SHA-256 verification and auto-resume"),
        SlideText(idx: "03", title: "Instant Clipboard Across Devices", sub: "Send text, links, and files across phone, tablet, Mac & PC"),
        SlideText(idx: "04", title: "Send to One Device or All Nearby", sub: "Encrypted mutual TLS 1.3 over your local network"),
        SlideText(idx: "05", title: "Auto-Save to Your Photo Library", sub: "8 languages, pause receiving anytime, free with zero tracking")
    ]),
    ("zh-Hans", [
        SlideText(idx: "01", title: "同一 Wi-Fi 与热点打开即连", sub: "免登录免扫码，设备间点对点直传不走云端"),
        SlideText(idx: "02", title: "原图、实况照片与长视频直传", sub: "不压画质，支持 SHA-256 校验与闪断续传"),
        SlideText(idx: "03", title: "跨平台文字与剪贴板直达", sub: "手机、平板与 Mac、Windows、Linux 电脑直接收发"),
        SlideText(idx: "04", title: "多设备在线随时切换接收端", sub: "全程双向 TLS 1.3 加密，仅在局域网内传输"),
        SlideText(idx: "05", title: "收到照片视频自动存入相册", sub: "支持八种语言，完全免费、无广告、无数据收集")
    ]),
    ("zh-Hant", [
        SlideText(idx: "01", title: "同一 Wi-Fi 與熱點開啟即連", sub: "免登入免掃碼，裝置間點對點直傳不走雲端"),
        SlideText(idx: "02", title: "原圖、原況照片與長影片直傳", sub: "不壓畫質，支援 SHA-256 校驗與斷線續傳"),
        SlideText(idx: "03", title: "跨平台文字與剪貼簿直達", sub: "手機、平板與 Mac、Windows、Linux 電腦直接收發"),
        SlideText(idx: "04", title: "多裝置在線隨時切換接收端", sub: "全程雙向 TLS 1.3 加密，僅在區域網路內傳送"),
        SlideText(idx: "05", title: "收到照片影片自動存入相簿", sub: "支援八種語言，完全免費、無廣告、無資料收集")
    ]),
    ("ja", [
        SlideText(idx: "01", title: "同じ Wi-Fi とテザリングで即接続", sub: "ログイン・QR コード不要、クラウドを経由せず直接転送"),
        SlideText(idx: "02", title: "無圧縮の写真・Live Photos・4K動画", sub: "SHA-256 検証と通信切断時の自動レジュームに対応"),
        SlideText(idx: "03", title: "端末間でクリップボードを直接共有", sub: "スマホ、タブレット、Mac、Windows、Linux 間で送受信"),
        SlideText(idx: "04", title: "送信先デバイスをワンタップ切替", sub: "ローカルネットワーク上で双方向 TLS 1.3 暗号化通信"),
        SlideText(idx: "05", title: "受信した写真と動画を自動保存", sub: "8言語対応・完全無料・広告なし・トラッキングなし")
    ]),
    ("ko", [
        SlideText(idx: "01", title: "같은 Wi-Fi와 핫스팟에서 바로 연결", sub: "로그인·QR 코드 없이 클라우드를 거치지 않는 직접 전송"),
        SlideText(idx: "02", title: "원본 사진, Live Photo 및 4K 동영상", sub: "SHA-256 무결성 검증과 끊김 후 자동 이어받기 지원"),
        SlideText(idx: "03", title: "기기 간 텍스트와 클립보드 즉시 전송", sub: "휴대폰, 태블릿, Mac, Windows, Linux 간 자유로운 공유"),
        SlideText(idx: "04", title: "원하는 수신 기기로 한 번에 전환", sub: "로컬 네트워크 내 양방향 TLS 1.3 종단간 암호화"),
        SlideText(idx: "05", title: "받은 사진과 동영상 사진 앱 자동 저장", sub: "8개 언어 지원 · 완전 무료 · 광고 및 데이터 수집 없음")
    ]),
    ("de-DE", [
        SlideText(idx: "01", title: "Direkter WLAN- & Hotspot-Transfer", sub: "Ohne Konten, ohne QR-Codes und ohne Cloud-Server"),
        SlideText(idx: "02", title: "Originalfotos, Live Photos & 4K", sub: "Paralleler Versand mit SHA-256-Prüfung & Fortsetzung"),
        SlideText(idx: "03", title: "Zwischenablage über alle Geräte", sub: "Text, Links und Dateien zwischen iPhone, iPad, Mac & PC"),
        SlideText(idx: "04", title: "Gezielt an ein Gerät oder an alle", sub: "Verschlüsseltes gegenseitiges TLS 1.3 im lokalen Netz"),
        SlideText(idx: "05", title: "Automatisch in Fotos sichern", sub: "8 Sprachen, jederzeit pausierbar, kostenlos ohne Tracking")
    ]),
    ("fr-FR", [
        SlideText(idx: "01", title: "Transfert direct Wi-Fi et partage", sub: "Sans compte, sans code QR et sans serveur cloud"),
        SlideText(idx: "02", title: "Photos originales, Live Photos et 4K", sub: "Envoi groupé avec contrôle SHA-256 et reprise auto"),
        SlideText(idx: "03", title: "Presse-papiers entre vos appareils", sub: "Texte, liens et fichiers entre mobile, iPad, Mac et PC"),
        SlideText(idx: "04", title: "Un destinataire précis ou tous", sub: "Chiffrement mutuel TLS 1.3 sur votre réseau local"),
        SlideText(idx: "05", title: "Sauvegarde auto dans Photos", sub: "8 langues, pause à tout moment, gratuit et sans pistage")
    ]),
    ("es-ES", [
        SlideText(idx: "01", title: "Envío directo por Wi-Fi y hotspot", sub: "Sin cuentas, sin códigos QR y sin servidores en la nube"),
        SlideText(idx: "02", title: "Fotos originales, Live Photos y 4K", sub: "Envío por lotes con verificación SHA-256 y reanudación"),
        SlideText(idx: "03", title: "Portapapeles entre dispositivos", sub: "Texto, enlaces y archivos entre móvil, iPad, Mac y PC"),
        SlideText(idx: "04", title: "Envía a un equipo o a todos cerca", sub: "Cifrado mutuo TLS 1.3 dentro de tu red local"),
        SlideText(idx: "05", title: "Guardado automático en tu fototeca", sub: "8 idiomas, pausa cuando quieras, gratis y sin rastreo")
    ])
]

struct CanvasSpec {
    let prefix: String
    let outW: Int
    let outH: Int
    let screenW: CGFloat
    let screenH: CGFloat
    let screenY: CGFloat
    let cornerR: CGFloat
    let bezelW: CGFloat
    let titleY: CGFloat
    let titleSz: CGFloat
    let subY: CGFloat
    let subSz: CGFloat
    let dynamicIsland: Bool
}

let iphoneSpec = CanvasSpec(
    prefix: "iphone",
    outW: 1290, outH: 2796,
    screenW: 1012, screenH: 2194,
    screenY: 458, cornerR: 96, bezelW: 22,
    titleY: 168, titleSz: 64,
    subY: 266, subSz: 35,
    dynamicIsland: true
)

let ipadSpec = CanvasSpec(
    prefix: "ipad",
    outW: 2048, outH: 2732,
    screenW: 1656, screenH: 2209,
    screenY: 416, cornerR: 56, bezelW: 24,
    titleY: 142, titleSz: 74,
    subY: 248, subSz: 40,
    dynamicIsland: false
)

let rawRoot = CommandLine.arguments[1]
let storeRoot = CommandLine.arguments[2]
let cs = CGColorSpace(name: CGColorSpace.sRGB)!
let accent = RGB(0xF05A28)

var totalGenerated = 0
for (locale, slides) in localeSlides {
    let outDir = "\(storeRoot)/\(locale)/screenshots"
    try FileManager.default.createDirectory(atPath: outDir, withIntermediateDirectories: true)

    for spec in [iphoneSpec, ipadSpec] {
        for s in slides {
            let W = spec.outW, H = spec.outH
            let ctx = makeOpaqueContext(width: W, height: H)

            let bgGrad = CGGradient(
                colorsSpace: cs,
                colors: [RGB(0xFFFDFB).cgColor(), RGB(0xF8F3EE).cgColor(), RGB(0xF3ECE5).cgColor()] as CFArray,
                locations: [0.0, 0.55, 1.0]
            )!
            ctx.drawLinearGradient(bgGrad, start: CGPoint(x: 0, y: 0), end: CGPoint(x: CGFloat(W), y: CGFloat(H)), options: [])

            let glow = CGGradient(
                colorsSpace: cs,
                colors: [accent.cgColor(alpha: 0.13), accent.cgColor(alpha: 0.0)] as CFArray,
                locations: [0.0, 1.0]
            )!
            ctx.drawRadialGradient(
                glow,
                startCenter: CGPoint(x: CGFloat(W) * 0.5, y: 220),
                startRadius: 0,
                endCenter: CGPoint(x: CGFloat(W) * 0.5, y: 220),
                endRadius: CGFloat(W) * 0.72,
                options: []
            )

            drawCenteredText(s.title, centerX: CGFloat(W) * 0.5, y: spec.titleY, size: spec.titleSz, bold: true, locale: locale, color: RGB(0x181615).cgColor(), in: ctx)
            drawCenteredText(s.sub, centerX: CGFloat(W) * 0.5, y: spec.subY, size: spec.subSz, bold: false, locale: locale, color: RGB(0x6E6762).cgColor(), in: ctx)

            let screenX = (CGFloat(W) - spec.screenW) * 0.5
            let screenRect = CGRect(x: screenX, y: spec.screenY, width: spec.screenW, height: spec.screenH)
            let bezelRect = screenRect.insetBy(dx: -spec.bezelW, dy: -spec.bezelW)
            let bezelPath = CGPath(roundedRect: bezelRect, cornerWidth: spec.cornerR + spec.bezelW * 0.85, cornerHeight: spec.cornerR + spec.bezelW * 0.85, transform: nil)

            ctx.saveGState()
            ctx.setShadow(offset: CGSize(width: 0, height: 28), blur: 68, color: RGB(0x1C1613).cgColor(alpha: 0.18))
            ctx.addPath(bezelPath)
            ctx.setFillColor(RGB(0x1F1D1C).cgColor())
            ctx.fillPath()
            ctx.restoreGState()

            ctx.addPath(bezelPath)
            ctx.setStrokeColor(RGB(0x3D3937).cgColor())
            ctx.setLineWidth(3.0)
            ctx.strokePath()

            let rawImg = loadCGImage("\(rawRoot)/\(locale)/\(spec.prefix)-\(s.idx).png")
            let screenPath = CGPath(roundedRect: screenRect, cornerWidth: spec.cornerR, cornerHeight: spec.cornerR, transform: nil)

            ctx.saveGState()
            ctx.addPath(screenPath)
            ctx.clip()

            ctx.setFillColor(RGB(0xFAF8F6).cgColor())
            ctx.fill(screenRect)

            let topInset: CGFloat = spec.dynamicIsland ? 112 : 52
            let contentRect = CGRect(x: screenRect.minX, y: screenRect.minY + topInset, width: screenRect.width, height: screenRect.height - topInset)
            ctx.translateBy(x: contentRect.minX, y: contentRect.maxY)
            ctx.scaleBy(x: 1, y: -1)
            ctx.draw(rawImg, in: CGRect(x: 0, y: 0, width: contentRect.width, height: contentRect.height))
            ctx.restoreGState()

            if spec.dynamicIsland {
                let pillW: CGFloat = 248
                let pillH: CGFloat = 68
                let pillRect = CGRect(x: CGFloat(W) * 0.5 - pillW * 0.5, y: screenRect.minY + 26, width: pillW, height: pillH)
                let pillPath = CGPath(roundedRect: pillRect, cornerWidth: pillH * 0.5, cornerHeight: pillH * 0.5, transform: nil)
                ctx.addPath(pillPath)
                ctx.setFillColor(RGB(0x141312).cgColor())
                ctx.fillPath()
            }

            let barW: CGFloat = spec.dynamicIsland ? 340 : 420
            let barH: CGFloat = 12
            let barRect = CGRect(x: CGFloat(W) * 0.5 - barW * 0.5, y: screenRect.maxY - 26, width: barW, height: barH)
            let barPath = CGPath(roundedRect: barRect, cornerWidth: 6, cornerHeight: 6, transform: nil)
            ctx.addPath(barPath)
            ctx.setFillColor(RGB(0x181615).cgColor(alpha: 0.22))
            ctx.fillPath()

            try saveJPEG(ctx, to: "\(outDir)/\(spec.prefix)-\(s.idx).jpg")
            totalGenerated += 1
        }
    }
}
print("Generated \(totalGenerated) App Store screenshots across \(localeSlides.count) locales")
