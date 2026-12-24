import WebKit

// Test the popover and minimum-size workbench offscreen. Serve only local files
// and never bind a real MyGo capability.
final class Harness: NSObject, WKURLSchemeHandler, WKScriptMessageHandler {
    func webView(_ webView: WKWebView, start task: WKURLSchemeTask) {
        guard let url = task.request.url, url.host == "localhost",
              let mime = ["css": "text/css", "js": "application/javascript", "html": "text/html"][url.pathExtension],
              let data = try? Data(contentsOf: URL(fileURLWithPath: "web/" + url.lastPathComponent)) else {
            task.didFailWithError(URLError(.fileDoesNotExist))
            return
        }
        task.didReceive(URLResponse(url: url, mimeType: mime, expectedContentLength: data.count, textEncodingName: "utf-8"))
        task.didReceive(data)
        task.didFinish()
    }

    func webView(_ webView: WKWebView, stop task: WKURLSchemeTask) {}

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        if let target = message.body as? [String: String], let view = message.webView {
            var main = URLComponents(string: "mygo://localhost/index.html")!
            main.queryItems = target.map { URLQueryItem(name: $0.key, value: $0.value) }
            view.frame = CGRect(x: 0, y: 0, width: 740, height: 500)
            view.load(URLRequest(url: main.url!))
            return
        }
        print(message.body)
        exit(message.body as? String == "PASS" ? 0 : 1)
    }
}

let reports = String(decoding: FileHandle.standardInput.readDataToEndOfFile(), as: UTF8.self)
let test = try String(contentsOfFile: "testdata/webview.js", encoding: .utf8)
let harness = Harness()
let config = WKWebViewConfiguration()
config.websiteDataStore = .nonPersistent()
config.setURLSchemeHandler(harness, forURLScheme: "mygo")
config.userContentController.add(harness, name: "result")
config.userContentController.addUserScript(WKUserScript(source: "const reports = \(reports);\n" + test,
                                                        injectionTime: .atDocumentStart, forMainFrameOnly: true))
let view = WKWebView(frame: CGRect(x: 0, y: 0, width: 376, height: 432), configuration: config)
view.load(URLRequest(url: URL(string: "mygo://localhost/index.html?view=popover")!))
DispatchQueue.main.asyncAfter(deadline: .now() + 15) { print("WebView timed out"); exit(1) }
RunLoop.main.run()
