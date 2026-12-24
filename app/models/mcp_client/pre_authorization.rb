class McpClient::PreAuthorization < Doorkeeper::OAuth::PreAuthorization
  # Doorkeeper stores validations on the declaring class, not its subclasses.
  singleton_class.delegate :validations, to: :superclass

  private

  def validate_redirect_uri
    McpClient.valid_redirect?(client.uid, redirect_uri)
  end
end
