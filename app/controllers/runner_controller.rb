class RunnerController < ActionController::API
  def workflow
    path = Rails.root.join("runner/assets/workflow.yml")
    body = path.read.gsub("COMMITKIN_ORIGIN", Rails.configuration.x.compatibility_origin)
    body = body.gsub("BINARY_DIGEST", RunnerRelease.digests.fetch("linux-amd64"))
    send_data body, filename: Execution::WORKFLOW, type: "text/yaml", disposition: "attachment"
  end

  around_action :with_authenticated_execution, except: :workflow

  def heartbeat
    head :no_content
  end

  def inputs
    response.headers["Cache-Control"] = "no-store"
    return head :forbidden unless @execution.repository_access?
    render json: @execution.inputs
  end

  def result
    return head :payload_too_large if request.raw_post.bytesize > 32.kilobytes
    report = params.expect(report: {}).to_h.slice("base", "candidate", "seconds")
    @execution.report!(report)
    head :no_content
  end

  private

  def with_authenticated_execution
    token = request.authorization.to_s.delete_prefix("Bearer ")
    begin
      claims = GitHubActionsIdentity.verify(token)
    rescue JWT::DecodeError
      return head :unauthorized
    end
    @execution = Execution.find(params[:id])
    head :forbidden unless @execution.with_authenticated_workflow(claims) { yield }
  end
end
