class AppsignalFilter < ActiveSupport::CurrentAttributes
  attribute :error_reported, :original_action

  def report(_error, **)
    # Completion notifications can report an error after the success callback.
    Appsignal.set_action(original_action) if original_action
    self.original_action = nil
    self.error_reported = true
  end

  def ignore_maintenance(job)
    # A direct perform_now shares the caller's transaction.
    ignore_success("Maintenance#success", original: "#{job.class.name}#perform") if job.provider_job_id
  end

  def ignore_success(action, original:)
    return if error_reported

    self.original_action = original
    Appsignal.set_action(action)
  end
end
