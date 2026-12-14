import AppKit

let output = URL(fileURLWithPath: CommandLine.arguments[1])
let iconSet = output.appendingPathComponent("Blackbird.iconset")
try FileManager.default.createDirectory(at: iconSet, withIntermediateDirectories: true)

func color(_ rgb: Int, _ alpha: CGFloat = 1) -> NSColor {
    NSColor(srgbRed: CGFloat(rgb >> 16) / 255, green: CGFloat((rgb >> 8) & 255) / 255,
            blue: CGFloat(rgb & 255) / 255, alpha: alpha)
}

func png(_ file: URL, _ width: Int, _ height: Int, _ scale: Int, _ draw: () -> Void) throws {
    let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: width * scale,
        pixelsHigh: height * scale, bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true,
        isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    bitmap.size = NSSize(width: width, height: height)
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
    draw()
    NSGraphicsContext.restoreGraphicsState()
    try bitmap.representation(using: .png, properties: [:])!.write(to: file)
}

// Same tangent arcs and two dots as the menu bar's Fibonacci bass clef.
func clef(_ x: CGFloat, _ y: CGFloat, _ unit: CGFloat, _ ink: NSColor) {
    NSGraphicsContext.saveGraphicsState()
    let transform = NSAffineTransform()
    transform.translateX(by: x, yBy: y)
    transform.scale(by: unit)
    transform.concat()
    ink.set()
    let p = NSBezierPath()
    p.lineWidth = 1.85
    p.lineCapStyle = .round
    let a = CGFloat(180 * (3 - sqrt(5.0)) - 90)
    for (cx, cy, r, start, end) in [(5.3,13.95,1.2,a,-90.0), (5.3,15.15,2.4,270,180),
        (6.5,15.15,3.6,180,90), (6.5,12.75,6,90,0), (2.9,12.75,9.6,0,-85)] {
        p.appendArc(withCenter: NSPoint(x: cx,y: cy), radius: r, startAngle: start, endAngle: end, clockwise: true)
    }
    p.stroke()
    for y in [10.25, 15.25] {
        NSBezierPath(ovalIn: NSRect(x: 16.25, y: y, width: 2.5, height: 2.5)).fill()
    }
    NSGraphicsContext.restoreGraphicsState()
}

for size in [16,32,128,256,512] {
    for scale in 1...2 {
        let suffix = scale == 1 ? "" : "@2x"
        let filename = "icon_\(size)x\(size)\(suffix).png"
        try png(iconSet.appendingPathComponent(filename), size, size, scale) {
            let transform = NSAffineTransform()
            transform.scale(by: CGFloat(size) / 1024)
            transform.concat()
            let body = NSBezierPath(roundedRect: NSRect(x:100,y:100,width:824,height:824), xRadius:188,yRadius:188)
            NSGraphicsContext.saveGraphicsState()
            let shadow = NSShadow()
            shadow.shadowOffset = NSSize(width:0,height:-14)
            shadow.shadowBlurRadius = CGFloat(size) * 0.03
            shadow.shadowColor = NSColor.black.withAlphaComponent(0.18)
            shadow.set()
            NSColor.white.setFill()
            body.fill()
            NSGraphicsContext.restoreGraphicsState()
            NSColor.black.withAlphaComponent(0.14).setStroke()
            body.lineWidth = 5
            body.stroke()
            clef(194,173,31,.black)
        }
    }
}

// Only disk images need the Finder background.
guard CommandLine.arguments.count > 2, !CommandLine.arguments[2].isEmpty else { exit(0) }
let label = CommandLine.arguments[2]

func text(_ value: String, _ y: CGFloat, _ font: NSFont, _ ink: NSColor) {
    let attrs: [NSAttributedString.Key: Any] = [.font:font, .foregroundColor:ink]
    let line = value as NSString
    line.draw(at:NSPoint(x: (640-line.size(withAttributes:attrs).width)/2, y:y), withAttributes:attrs)
}

for scale in 1...2 {
    try png(output.appendingPathComponent(scale == 1 ? "install.png" : "install@2x.png"), 640, 404, scale) {
        let bounds = NSRect(x:0, y:0, width:640, height:404)
        NSGradient(starting:color(0xfaf8f2),ending:color(0xe6edf5))!.draw(in:bounds,angle:285)
        let ink = color(0x162135)
        text("Blackbird", 338, .systemFont(ofSize:32,weight:.bold), ink)
        text("将 Blackbird 拖入右侧的「应用程序」", 307, .systemFont(ofSize:15), color(0x495970))
        let arrow = NSBezierPath()
        arrow.lineWidth = 3
        arrow.lineCapStyle = .round
        arrow.lineJoinStyle = .round
        arrow.move(to:NSPoint(x:291,y:205))
        arrow.line(to:NSPoint(x:349,y:205))
        arrow.move(to:NSPoint(x:336,y:218))
        arrow.line(to:NSPoint(x:349,y:205))
        arrow.line(to:NSPoint(x:336,y:192))
        color(0x647891).setStroke()
        arrow.stroke()
        for i in 0...4 {
            let line = NSBezierPath()
            line.move(to:NSPoint(x:0,y:CGFloat(48+i*6)))
            line.line(to:NSPoint(x:128,y:CGFloat(48+i*6)))
            line.move(to:NSPoint(x:512,y:CGFloat(48+i*6)))
            line.line(to:NSPoint(x:640,y:CGFloat(48+i*6)))
            color(0x8299b5,0.32).setStroke()
            line.stroke()
        }
        text("启动后，点击菜单栏的低音谱号管理辅助服务", 60, .systemFont(ofSize:14,weight:.medium), ink)
        text(label, 33, .systemFont(ofSize:12), color(0x56657a))
    }
}
