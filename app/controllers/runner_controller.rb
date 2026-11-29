class RunnerController < ActionController::API
  include ActionController::HttpAuthentication::Token::ControllerMethods

  # The runner requests its GitHub Actions identity token for this audience.
  OIDC_AUDIENCE = "commitkin-compatibility"

  around_action :with_authenticated_execution, except: :workflow

  def workflow
    digest = RunnerRelease.digests["linux-amd64"] or return head :service_unavailable
    body = Rails.root.join("runner/assets/workflow.yml").read
      .gsub("COMMITKIN_ORIGIN", Rails.configuration.x.compatibility_origin)
      .gsub("BINARY_DIGEST", digest)
    send_data body, filename: Execution::WORKFLOW, type: "text/yaml", disposition: "attachment"
  end

  def heartbeat
    @execution.heartbeat!
    head :no_content
  end

  def inputs
    response.headers["Cache-Control"] = "no-store"
    return head :forbidden unless @execution.repository_access?

    @execution.start!(request.user_agent.to_s[%r{\Acommitkin/(\S+)}, 1])
    render json: @execution.inputs
  end

  def result
    return head :content_too_large if request.raw_post.bytesize > 32.kilobytes

    @execution.report!(params.expect(report: {}).to_h.slice("base", "candidate", "seconds", "error", "detail"))
    head :no_content
  end

  private

  def with_authenticated_execution
    token = authenticate_with_http_token { |value, _options| value }
    return head :unauthorized unless token

    begin
      claims = GitHubActionsIdentity.verify(token, audience: OIDC_AUDIENCE, cache: Rails.cache)
    rescue JWT::DecodeError
      return head :unauthorized
    end
    @execution = Execution.find(params[:id])
    head :forbidden unless @execution.with_authenticated_workflow(claims) { yield }
  end
end
