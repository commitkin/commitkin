namespace :commitkin do
  namespace :erasures do
    desc "Reapply completed deletions and minimize legacy GitHub data before serving traffic"
    task recover: :environment do
      Erasure::Journal.replay!
      WebhookDelivery.minimize_stored!
      detached = Execution.where(consumer_id: nil)
      detached.verification.delete_all
      Execution.erase_consumer_details!(detached.where("command <> '' OR locked_version <> '' OR evidence <> '{}' OR consumer_sha IS NOT NULL OR workflow_run_id IS NOT NULL OR runner_version IS NOT NULL OR runner_seconds IS NOT NULL OR status = 'pending'"))
    end
  end
end
