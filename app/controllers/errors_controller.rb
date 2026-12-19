class ErrorsController < ActionController::Base
  PUBLIC_EXCEPTIONS = ActionDispatch::PublicExceptions.new(Rails.public_path)
  PAGES = { 400 => :bad_request, 404 => :not_found, 406 => :unsupported_browser, 422 => :rejected, 500 => :internal_error }

  def self.call(env)
    request = ActionDispatch::Request.new(env)
    status = request.path_info.delete_prefix("/").to_i
    if env["action_dispatch.original_request_method"] == "HEAD" || status == 406 || !PAGES.key?(status)
      return PUBLIC_EXCEPTIONS.call(env)
    end

    format = request.format
    unless format.html? || format == Mime::ALL
      response = PUBLIC_EXCEPTIONS.call(env)
      # PublicExceptions falls back to HTML for formats it cannot serialize.
      return response unless response[1][ActionDispatch::Constants::X_CASCADE] == "pass"
    end

    original_error = env["action_dispatch.exception"] if env["action_dispatch.report_exception"]
    page(status, original_error:).to_a
  end

  def self.page(status, original_error: nil)
    # A fresh renderer avoids parsing the request that caused the error again.
    html = render(template: "errors/show", layout: "errors", locals: { status:, reason: PAGES.fetch(status) })
    ActionDispatch::Response.create(status, {}, [ html ])
  rescue StandardError => error
    # Rails marks the entire cause chain as reported, including the original failure.
    Rails.error.report(original_error, handled: false, source: "application.action_dispatch") if original_error
    Rails.error.report(error, severity: :error)
    ActionDispatch::Response.create(500, {}, [ Rails.public_path.join("500.html").read ])
  end
end
