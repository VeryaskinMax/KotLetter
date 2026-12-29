import SwiftUI

struct ProfileMenuField: View {
  @Environment(\.mailButtonSize) private var buttons
  let title: String
  let choices: [String]
  let selected: String
  var label: (String) -> String = { $0 }
  var symbol: (String) -> String = { _ in "envelope" }
  var providerIcons = false
  var separateLast = false
  var destructive: (String) -> Bool = { _ in false }
  let choose: (String) -> Void
  @ViewBuilder private func icon(_ key: String) -> some View {
    if providerIcons, let service = MailProvider(rawValue: key) { ServiceIcon(provider: service) }
    else { Image(systemName: symbol(key)) }
  }
  var body: some View {
    VStack(alignment: .leading, spacing: 5) {
      Text(title).font(.subheadline.bold())
      ChoiceMenu(title: title, choices: choices, selected: selected, label: label, symbol: symbol,
                 providerIcons: providerIcons, separateLast: separateLast, destructive: destructive, width: 330, choose: choose) {
        HStack {
          icon(selected)
          Text(label(selected)).lineLimit(1)
          Spacer()
          Image(systemName: "chevron.down").font(.system(size: buttons.text - 2))
        }.padding(.horizontal, 10).mailActionLabel().frame(minHeight: 35)
          .background(MailStyle.paper, in: RoundedRectangle(cornerRadius: 6))
          .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(MailStyle.line))
      }
    }
  }
}

struct ProfileActionStyle: ButtonStyle {
  @Environment(\.mailButtonSize) private var buttons
  let primary: Bool
  @Environment(\.isEnabled) private var enabled
  func makeBody(configuration: Configuration) -> some View {
    configuration.label.font(.system(size: buttons.text, weight: .bold)).padding(.horizontal, 12).frame(minHeight: 35 + buttons.extra)
      .foregroundStyle(primary ? .white : MailStyle.ink)
      .background(primary ? Color.accentColor : MailStyle.paper, in: RoundedRectangle(cornerRadius: 7))
      .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(primary ? .clear : MailStyle.line))
      .opacity(!enabled ? 0.5 : configuration.isPressed ? 0.8 : 1)
      .modifier(HandCursor())
  }
}

struct ProfileDisclosure<Content: View>: View {
  @Environment(\.mailButtonSize) private var buttons
  let title: String
  let id: String
  @Binding var expanded: Bool
  let content: Content
  init(_ title: String, id: String, expanded: Binding<Bool>, @ViewBuilder content: () -> Content) {
    self.title = title
    self.id = id
    _expanded = expanded
    self.content = content()
  }
  var body: some View {
    VStack(alignment: .leading, spacing: 4) {
      Button { expanded.toggle() } label: {
        HStack(spacing: 7) {
          Image(systemName: expanded ? "chevron.down" : "chevron.right").font(.system(size: buttons.text - 2, weight: .bold)).frame(width: buttons.text)
          Text(title)
          Spacer()
        }.padding(.horizontal, 6).mailActionLabel().frame(minHeight: 30).contentShape(Rectangle())
      }.buttonStyle(MailButtonStyle()).accessibilityIdentifier(id)
        .accessibilityValue(expanded ? L("expanded") : L("collapsed"))
      if expanded { content.padding(.leading, 7) }
    }
  }
}

struct ServiceIcon: View {
  let provider: MailProvider
  var body: some View {
    Group {
      switch provider {
      case .yandex:
        ZStack {
          Circle().fill(Color(red: 0.97, green: 0.2, blue: 0.12))
          Text("Я").font(.system(size: 15, weight: .semibold)).foregroundStyle(.white)
        }
      case .gmail:
        Canvas { context, _ in
          func patch(_ color: Color, _ points: [CGPoint]) {
            var path = Path()
            path.addLines(points)
            path.closeSubpath()
            context.fill(path, with: .color(color))
          }
          patch(Color(red: 0.26, green: 0.52, blue: 0.96), [.init(x:0,y:5), .init(x:4,y:7), .init(x:4,y:17), .init(x:0,y:17)])
          patch(Color(red: 0.20, green: 0.66, blue: 0.33), [.init(x:16,y:7), .init(x:20,y:5), .init(x:20,y:17), .init(x:16,y:17)])
          patch(.red, [.init(x:0,y:3), .init(x:3,y:3), .init(x:10,y:8), .init(x:17,y:3), .init(x:20,y:3), .init(x:20,y:7), .init(x:10,y:14), .init(x:0,y:7)])
          patch(.orange, [.init(x:16,y:4), .init(x:18,y:2.5), .init(x:20,y:3), .init(x:20,y:7), .init(x:16,y:10)])
        }
      case .outlook:
        ZStack(alignment: .leading) {
          Image(systemName: "envelope.fill").font(.system(size: 16)).foregroundStyle(.cyan).offset(x: 2)
          Text("O").font(.system(size: 9, weight: .heavy)).foregroundStyle(.white)
            .frame(width: 12, height: 13).background(.blue, in: RoundedRectangle(cornerRadius: 2))
        }
      case .mail:
        Text("@").font(.system(size: 17, weight: .bold)).foregroundStyle(.orange)
          .frame(maxWidth: .infinity, maxHeight: .infinity).background(.blue, in: RoundedRectangle(cornerRadius: 5))
      case .icloud:
        Image(systemName: "icloud.fill").font(.system(size: 17)).foregroundStyle(.cyan.gradient)
      case .custom:
        Image(systemName: "slider.horizontal.3").foregroundStyle(.secondary)
      }
    }.frame(width: 20, height: 20).accessibilityHidden(true)
  }
}
