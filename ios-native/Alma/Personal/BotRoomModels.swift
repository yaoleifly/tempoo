import Foundation

/// Which model each bot of a room answers with, in the order the computer
/// picks it (server-go botTurnModel): the bot's own, else the room's, else the
/// default one. Desktop's botRoomModel.
enum BotRoomModels {
    static func key(bot: String?, room: String?, fallback: String?) -> String? {
        [bot, room, fallback].lazy
            .compactMap { $0?.trimmingCharacters(in: .whitespacesAndNewlines) }
            .first { !$0.isEmpty }
    }

    /// The model's name as the pickers write it. A bot's own model may be
    /// typed without its provider: it is then the one model of that id.
    static func name(_ key: String, in models: [ModelInfo]) -> String {
        if let m = model(key, in: models) { return m.name }
        let id = key.split(separator: ":", maxSplits: 1).last.map(String.init) ?? key
        return ModelInfo.shortName(id)
    }

    private static func model(_ key: String, in models: [ModelInfo]) -> ModelInfo? {
        if let m = models.first(where: { $0.id == key }) { return m }
        let same = models.filter { $0.modelId == key }
        return same.count == 1 ? same[0] : nil
    }

    /// The harness a model runs in: an ACP agent's own ("Claude Code"), or
    /// Alma's loop for every other model. The computer's botRan.
    static func harness(_ m: ModelInfo) -> String {
        guard m.agent else { return "Alma" }
        let name = m.providerName.replacingOccurrences(of: "(ACP)", with: "").trimmingCharacters(in: .whitespaces)
        return name.isEmpty ? m.providerId : name
    }

    /// "Claude Code · Opus 5.6": what runs a bot. A name is never said twice:
    /// the bot called Alma on Alma's own loop gives its model alone, and an
    /// agent whose model has only the agent's name gives that. Desktop's
    /// botRanLabel.
    static func ran(bot: String, harness: String?, model: String?) -> String? {
        guard let harness, !harness.isEmpty else { return nil }
        guard let model, !model.isEmpty, model != harness else { return harness == bot ? nil : harness }
        return harness == bot ? model : "\(harness) · \(model)"
    }

    /// What a bot with this model runs on now. A model that is not on offer
    /// has no harness to name, only itself.
    static func runs(bot: String, key: String?, in models: [ModelInfo]) -> String? {
        guard let key else { return nil }
        guard let m = model(key, in: models) else { return name(key, in: models) }
        return ran(bot: bot, harness: harness(m), model: m.name)
    }

    /// The line under a member's name.
    static func caption(slug: String, role: String?, model: String?) -> String {
        ["@\(slug)", role, model].compactMap { $0 }.joined(separator: " · ")
    }
}

extension AppModel {
    /// What a bot is set to run on: its model, else its chat's, else the
    /// default. Desktop's botRunsLabel.
    func botRuns(name: String, model: String?, dmThreadId: String?) -> String? {
        let own = model?.trimmingCharacters(in: .whitespacesAndNewlines)
        let chat = own?.isEmpty == false ? nil : dmThreadId.flatMap { id in threads.first { $0.id == id }?.model }
        return BotRoomModels.runs(bot: name, key: BotRoomModels.key(bot: own, room: chat, fallback: settings.defaultModel), in: models)
    }
}
