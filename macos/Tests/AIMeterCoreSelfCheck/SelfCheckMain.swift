import Foundation

@main
struct SelfCheckMain {
    @MainActor
    static func main() async {
        let runner = CheckRunner()
        await runModelAndFormatterChecks(runner)
        await runStoreChecks(runner)
        let code = runner.finish()
        exit(code)
    }
}
