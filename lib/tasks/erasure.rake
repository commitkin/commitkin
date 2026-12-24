namespace :commitkin do
  namespace :erasures do
    desc "Reapply completed deletions and minimize legacy GitHub data before serving traffic"
    task recover: :environment do
      Erasure::Journal.replay!
      WebhookDelivery.minimize_stored!
      Execution.erase_detached_details!
    end
  end
end
