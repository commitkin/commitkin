module GitHub
  module Identity
    BOT_SUFFIX = "[bot]".freeze
    COPILOT_LOGIN = "Copilot".freeze

    module_function

    def bot_login?(login)
      return false if login.blank?

      return true if login == COPILOT_LOGIN

      login.end_with?(BOT_SUFFIX)
    end

    def bot_type?(type)
      return false if type.blank?

      type.casecmp?("bot")
    end

    def bot?(identity)
      return false if identity.blank?

      login = value_for(identity, :login) ||
        value_for(identity, :username) ||
        value_for(identity, :name)

      bot_login?(login) || bot_type?(value_for(identity, :type))
    end

    def login(identity)
      value_for(identity, :login) ||
        value_for(identity, :username) ||
        value_for(identity, :name)
    end

    def id(identity)
      value_for(identity, :id)
    end

    def node_id(identity)
      value_for(identity, :node_id)
    end

    def value_for(identity, key)
      return if identity.blank?

      normalized = if identity.respond_to?(:with_indifferent_access)
        identity.with_indifferent_access
      else
        identity
      end

      normalized[key] || normalized[key.to_s]
    end
  end
end
