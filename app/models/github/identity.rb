module GitHub
  module Identity
    module_function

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
